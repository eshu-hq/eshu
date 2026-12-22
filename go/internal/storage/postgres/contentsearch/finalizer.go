// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contentsearch

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/telemetry/contract"
)

// Outcome is the closed outcome label of
// eshu_dp_content_search_index_finalize_runs_total.
type Outcome string

// The Outcome values. A poll whose trigger does not hold has no outcome and is
// not counted.
const (
	OutcomeSuccess  Outcome = telemetry.ContentSearchIndexFinalizeOutcomeSuccess
	OutcomeSkipped  Outcome = telemetry.ContentSearchIndexFinalizeOutcomeSkipped
	OutcomeError    Outcome = telemetry.ContentSearchIndexFinalizeOutcomeError
	OutcomeCanceled Outcome = telemetry.ContentSearchIndexFinalizeOutcomeCanceled
)

// LoopName is the maintgate loop label of this finalizer.
const LoopName = "content_search_index_finalize"

const (
	defaultPollInterval       = 30 * time.Second
	defaultMaxBackoff         = time.Hour
	defaultStaleBuildingAfter = 15 * time.Minute
	requiredDrainedPolls      = 2
	failureClass              = "content_search_index_finalize_failed"
)

// Database is the pool the finalizer reads and builds through; pass
// postgres.SQLDB.
type Database interface {
	db.Queryer
	db.Beginner
}

// BuildFunc runs one non-waiting build attempt. The default is
// postgres.TryEnsureContentSearchIndexes.
type BuildFunc func(context.Context, db.Beginner) (postgres.ContentSearchIndexTryOutcome, error)

// MaintenanceGate is the shared reducer maintenance admission gate
// (maintgate.Gate). Acquire returns a nil release on every pause or error.
type MaintenanceGate interface {
	Acquire(ctx context.Context, loopName string) (release func(), pausedReason string, err error)
}

// Options tunes a Finalizer. Zero values take the defaults.
type Options struct {
	// PollInterval is the wait between polls. Default 30 s.
	PollInterval time.Duration
	// MaxBackoff caps the wait after consecutive error polls; the wait doubles
	// from PollInterval per failure. Default 1 h.
	MaxBackoff time.Duration
	// StaleBuildingAfter is the age past which a building claim is treated as
	// abandoned and may be reclaimed. Default 15 min.
	StaleBuildingAfter time.Duration
	// Logger receives content_search_index_finalize.* events. Nil discards.
	Logger *slog.Logger
	// Instruments receives the finalizer metrics. Nil records nothing.
	Instruments *telemetry.Instruments
	// Tracer opens one span per build attempt. Nil uses a no-op tracer.
	Tracer trace.Tracer
	// Gate optionally pauses build attempts. Nil is ungated. Ready and
	// waiting polls never acquire it.
	Gate MaintenanceGate
	// Build overrides the build attempt, for tests.
	Build BuildFunc
}

// Result is one poll's verdict. Counted polls carry an Outcome.
type Result struct {
	Outcome Outcome
	Reason  string
	Counted bool

	buildRan      bool
	buildDuration time.Duration
}

// Finalizer builds the deferred content substring indexes once the queue has
// drained, when no bootstrap-index run is there to do it (#9964). It is not
// safe for concurrent use; run one per process.
type Finalizer struct {
	database       Database
	options        Options
	drainedPolls   int
	failures       int
	lastWaitReason string
}

// NewFinalizer returns a Finalizer that reads and builds through database.
func NewFinalizer(database Database, options Options) *Finalizer {
	if options.PollInterval <= 0 {
		options.PollInterval = defaultPollInterval
	}
	if options.MaxBackoff <= 0 {
		options.MaxBackoff = defaultMaxBackoff
	}
	if options.StaleBuildingAfter <= 0 {
		options.StaleBuildingAfter = defaultStaleBuildingAfter
	}
	if options.Logger == nil {
		options.Logger = slog.New(slog.DiscardHandler)
	}
	if options.Tracer == nil {
		options.Tracer = noop.NewTracerProvider().Tracer(telemetry.DefaultSignalName)
	}
	if options.Build == nil {
		options.Build = postgres.TryEnsureContentSearchIndexes
	}
	return &Finalizer{database: database, options: options}
}

// Run polls until ctx ends and returns nil then. The first poll runs at once.
// A failed poll is logged, counted, and retried after a backoff; it is never
// returned.
func (f *Finalizer) Run(ctx context.Context) error {
	for {
		result, _ := f.Tick(ctx)
		if ctx.Err() != nil {
			return nil
		}
		timer := time.NewTimer(f.nextDelay(result.Outcome))
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
}

// nextDelay returns PollInterval, doubled per consecutive error up to
// MaxBackoff; any other outcome resets the backoff.
func (f *Finalizer) nextDelay(outcome Outcome) time.Duration {
	if outcome != OutcomeError {
		f.failures = 0
		return f.options.PollInterval
	}
	f.failures++
	return backoff(f.options.PollInterval, f.options.MaxBackoff, f.failures)
}

func backoff(poll, limit time.Duration, failures int) time.Duration {
	delay := poll
	for i := 0; i < failures && delay < limit; i++ {
		delay *= 2
	}
	return min(delay, limit)
}

// Tick runs one poll and records its signals. The error is non-nil only with
// OutcomeError; a poll that shutdown cut short is OutcomeCanceled with a nil
// error.
func (f *Finalizer) Tick(ctx context.Context) (Result, error) {
	result, err := f.tick(ctx)
	if err != nil && ctx.Err() != nil {
		f.options.Logger.WarnContext(ctx, "content search index finalize canceled by shutdown",
			telemetry.EventAttr("content_search_index_finalize.canceled"), "error", err.Error())
		result.Outcome, result.Reason, result.Counted, err = OutcomeCanceled, ReasonCanceled, true, nil
	}
	if result.Counted {
		f.options.Instruments.RecordContentSearchIndexFinalizeRun(ctx, string(result.Outcome))
	}
	if result.buildRan {
		f.options.Instruments.RecordContentSearchIndexFinalizeDuration(ctx, string(result.Outcome), result.buildDuration.Seconds())
	}
	if err != nil {
		f.options.Logger.ErrorContext(ctx, "content search index finalize failed",
			telemetry.EventAttr("content_search_index_finalize.failed"),
			"failure_class", failureClass, "error", err.Error(),
			"next_retry_seconds", backoff(f.options.PollInterval, f.options.MaxBackoff, f.failures+1).Seconds())
	}
	return result, err
}

func (f *Finalizer) tick(ctx context.Context) (Result, error) {
	state, err := readIndexState(ctx, f.database)
	if err != nil {
		f.drainedPolls = 0
		return Result{Outcome: OutcomeError, Reason: ReasonFailed, Counted: true}, err
	}
	if ok, reason := state.buildEligible(f.options.StaleBuildingAfter); !ok {
		return f.wait(ctx, reason, state), nil
	}
	drain, err := readDrainState(ctx, f.database)
	if err != nil {
		f.drainedPolls = 0
		return Result{Outcome: OutcomeError, Reason: ReasonFailed, Counted: true}, err
	}
	if ok, reason := drain.drained(); !ok {
		return f.wait(ctx, reason, state), nil
	}
	f.drainedPolls++
	if f.drainedPolls < requiredDrainedPolls {
		f.logWait(ctx, ReasonDrainDebounce, state)
		return Result{Reason: ReasonDrainDebounce}, nil
	}
	release, paused, err := f.acquireGate(ctx)
	if err != nil {
		return Result{Outcome: OutcomeError, Reason: ReasonFailed, Counted: true}, err
	}
	if paused {
		f.logSkipped(ctx, ReasonGatePaused, state)
		return Result{Outcome: OutcomeSkipped, Reason: ReasonGatePaused, Counted: true}, nil
	}
	defer release()
	return f.build(ctx, state)
}

// wait resets the drain debounce and returns the uncounted verdict.
func (f *Finalizer) wait(ctx context.Context, reason string, state indexState) Result {
	f.drainedPolls = 0
	f.logWait(ctx, reason, state)
	return Result{Reason: reason}
}

// acquireGate admits one build attempt. A paused gate, or a gate whose probe
// failed while ctx is live, returns paused=true; the pass is skipped.
func (f *Finalizer) acquireGate(ctx context.Context) (release func(), paused bool, err error) {
	if f.options.Gate == nil {
		return func() {}, false, nil
	}
	release, reason, gateErr := f.options.Gate.Acquire(ctx, LoopName)
	if gateErr != nil {
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		return nil, true, nil
	}
	if reason != "" {
		return nil, true, nil
	}
	return release, false, nil
}

func (f *Finalizer) build(ctx context.Context, state indexState) (Result, error) {
	ctx, span := f.options.Tracer.Start(ctx, contract.SpanContentSearchIndexFinalize)
	defer span.End()
	f.lastWaitReason = ""
	f.options.Logger.InfoContext(ctx, "content search index finalize started",
		telemetry.EventAttr("content_search_index_finalize.started"),
		"state", state.State, "build_age_seconds", state.BuildAge.Seconds())
	started := time.Now()
	outcome, err := f.options.Build(ctx, f.database)
	result := Result{Counted: true, buildRan: true, buildDuration: time.Since(started)}
	if err != nil {
		result.Outcome, result.Reason = OutcomeError, ReasonFailed
		if ctx.Err() != nil {
			result.Outcome, result.Reason = OutcomeCanceled, ReasonCanceled
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, "content search index finalize "+result.Reason)
		span.SetAttributes(attribute.String("outcome", string(result.Outcome)), attribute.String("reason", result.Reason))
		return result, fmt.Errorf("finalize content search indexes: %w", err)
	}
	switch outcome {
	case postgres.ContentSearchIndexTryBuilt:
		result.Outcome, result.Reason = OutcomeSuccess, ReasonBuilt
		f.drainedPolls = 0
		f.options.Instruments.RecordContentSearchIndexFinalizeLastSuccess(ctx, time.Now().Unix())
		f.options.Logger.InfoContext(ctx, "content search index finalize completed",
			telemetry.EventAttr("content_search_index_finalize.completed"),
			"outcome", string(result.Outcome), "duration_seconds", result.buildDuration.Seconds())
	case postgres.ContentSearchIndexTryLockBusy:
		result.Outcome, result.Reason = OutcomeSkipped, ReasonLockBusy
		f.logSkipped(ctx, result.Reason, state)
	case postgres.ContentSearchIndexTryAlreadyReady:
		result.Outcome, result.Reason = OutcomeSkipped, ReasonAlreadyReady
		f.logSkipped(ctx, result.Reason, state)
	default:
		result.Outcome, result.Reason = OutcomeError, ReasonFailed
		span.SetStatus(codes.Error, "unknown build outcome")
		return result, fmt.Errorf("finalize content search indexes: unknown outcome %q", outcome)
	}
	span.SetAttributes(attribute.String("outcome", string(result.Outcome)), attribute.String("reason", result.Reason))
	return result, nil
}

// logWait logs an uncounted poll: idle (Debug) when ready or rowless, waiting
// at Info when the reason changed since the last poll and at Debug otherwise,
// so a not-ready deployment explains itself without a line per poll.
func (f *Finalizer) logWait(ctx context.Context, reason string, state indexState) {
	event, level := "content_search_index_finalize.waiting", slog.LevelDebug
	if reason == ReasonReady || reason == ReasonNoStateRow {
		event = "content_search_index_finalize.idle"
	} else if reason != f.lastWaitReason {
		level = slog.LevelInfo
	}
	f.lastWaitReason = reason
	f.options.Logger.Log(ctx, level, "content search index finalize waiting",
		telemetry.EventAttr(event), "reason", reason, "state", state.State,
		"drained_polls", f.drainedPolls)
}

func (f *Finalizer) logSkipped(ctx context.Context, reason string, state indexState) {
	f.options.Logger.InfoContext(ctx, "content search index finalize skipped",
		telemetry.EventAttr("content_search_index_finalize.skipped"), "reason", reason, "state", state.State)
}
