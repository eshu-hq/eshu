// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package obligation

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// Activation finalize outcomes, mirroring storage/postgres/activation. The
// runner adds lease_lost and error for a Finalize that returned an error.
const (
	OutcomeCompleted     = "completed"
	OutcomePhaseNotReady = "phase_not_ready"
	OutcomeWorkPending   = "work_pending"
	OutcomeObsolete      = "obsolete"
	OutcomeNotOwner      = "not_owner"
	OutcomeMissing       = "missing"
	// OutcomeInapplicable retires an obligation whose generation can
	// never carry a backward-evidence phase (no repository fact, or a
	// repository the shipped active-repository read does not map to it).
	OutcomeInapplicable        = "inapplicable"
	activationOutcomeLeaseLost = "lease_lost"
	activationOutcomeError     = "error"
)

const (
	defaultActivationMaxPerCycle     = 32
	defaultActivationCatchUpPageSize = 500
	defaultActivationPruneRetention  = 24 * time.Hour
	defaultActivationPruneLimit      = 500
)

// DefaultActivationLease is how long one claim holds an obligation when the
// operator sets no ESHU_ACTIVATION_OBLIGATION_LEASE override. An obligation
// left open is retried after its lease expires. The 30-minute interim value
// is the arbiter-ruled #7638 item-2 default: the measured 395 s full-corpus
// (984-scope) pass fits inside the lease-minus-a-fifth deadline (24 minutes),
// while the 2-minute default timed out (8 timeouts, 0 completions) and 30
// minutes completed 3/3. Lower back only when a corpus-scale targeted pass
// measurement re-measures p99 far below the deadline.
const DefaultActivationLease = 30 * time.Minute

// DefaultActivationPollInterval is the wait after a cycle that claimed
// nothing when the operator sets no ESHU_ACTIVATION_OBLIGATION_POLL_INTERVAL
// override.
const DefaultActivationPollInterval = 10 * time.Second

// DefaultActivationWorkers is the number of concurrent claim loops when the
// operator sets no ESHU_ACTIVATION_OBLIGATION_WORKERS override.
const DefaultActivationWorkers = 1

// Obligation is one claimed exact-generation activation obligation
// (#7584).
type Obligation struct {
	ScopeID      string
	GenerationID string
	LeaseOwner   string
	LeaseToken   int64
	LeaseUntil   time.Time
	CreatedAt    time.Time
}

// FinalizeResult reports one Finalize: a closed outcome, the
// number of deployment_mapping rows whose wake committed, and, for a
// work_pending requeue, the most time before the obligation is claimable
// again.
type FinalizeResult struct {
	Outcome string
	Woken   int
	// RetryAfter is set only when Finalize shortened the lease (work_pending,
	// #12581); the runner reports it as retry_after_seconds. Zero means the
	// outcome kept or ended the claim lease.
	RetryAfter time.Duration
}

// CatchUpPage reports one bounded catch-up page.
type CatchUpPage struct {
	NextCursor string
	Scanned    int
	Inserted   int
}

// Stats is the per-status census of the obligation table.
type Stats struct {
	ByState       map[string]int64
	OldestOpenAge time.Duration
}

// Store is the storage port of the consumer. The
// Postgres implementation is storage/postgres/activation.RunnerStore.
type Store interface {
	ClaimActivation(ctx context.Context, owner string, lease time.Duration) (*Obligation, error)
	FinalizeActivation(ctx context.Context, work Obligation) (FinalizeResult, error)
	RetireActivationInapplicable(ctx context.Context, work Obligation) (FinalizeResult, error)
	CatchUpActivations(ctx context.Context, cursor string, pageSize int) (CatchUpPage, error)
	PruneActivations(ctx context.Context, retention time.Duration, limit int) (int, error)
	ActivationStats(ctx context.Context) (Stats, error)
}

// Maintainer is the maintenance port: it must publish the exact
// generation's backward-evidence phase (and its evidence) when the
// generation can have one. The runner calls it only after a Finalize found
// the phase missing. Whole-corpus maintenance is a test control arm only; it
// is not an admissible shipped implementation (#7584).
type Maintainer interface {
	MaintainActivation(ctx context.Context, work Obligation) error
}

// Config bounds the consumer.
type Config struct {
	// Owner is this process's lease owner; it must be unique per process.
	Owner string
	// Lease is how long one claim holds an obligation. An obligation left
	// open (phase not ready, failed or held callback) is retried after its
	// lease expires; a work_pending Finalize shortens the lease to the
	// store's retry delay instead (#12581).
	Lease time.Duration
	// PollInterval is the wait after a cycle that claimed nothing.
	PollInterval time.Duration
	// Workers is the number of concurrent claim loops in this process; each
	// claims through SKIP LOCKED, so replicas and workers never share work.
	Workers int
	// MaxPerCycle bounds how many obligations one worker settles before the
	// cycle's housekeeping runs.
	MaxPerCycle int
	// CatchUpPageSize bounds the scopes one catch-up page reads.
	CatchUpPageSize int
	// PruneRetention keeps finished obligations this long before the prune.
	PruneRetention time.Duration
	// PruneLimit bounds the rows one prune deletes.
	PruneLimit int
}

func (c Config) withDefaults() Config {
	if c.Lease <= 0 {
		c.Lease = DefaultActivationLease
	}
	if c.PollInterval <= 0 {
		c.PollInterval = DefaultActivationPollInterval
	}
	if c.Workers <= 0 {
		c.Workers = DefaultActivationWorkers
	}
	if c.MaxPerCycle <= 0 {
		c.MaxPerCycle = defaultActivationMaxPerCycle
	}
	if c.CatchUpPageSize <= 0 {
		c.CatchUpPageSize = defaultActivationCatchUpPageSize
	}
	if c.PruneRetention <= 0 {
		c.PruneRetention = defaultActivationPruneRetention
	}
	if c.PruneLimit <= 0 {
		c.PruneLimit = defaultActivationPruneLimit
	}
	return c
}

// Runner is the resolution engine's consumer of
// activation obligations (#7584). Each worker claims one obligation at a
// time, finalizes it, calls the maintenance port only when the exact phase is
// missing, and finalizes again. Housekeeping (one catch-up page, one bounded
// prune, the census gauges) runs once per cycle on one worker. Nil disables
// the consumer; obligations then stay pending, one per activated generation,
// until retention removes their generation.
type Runner struct {
	Store       Store
	Maintainer  Maintainer
	Config      Config
	Instruments *telemetry.Instruments
	Logger      *slog.Logger
	// Tracer, when set, opens one span per settle. Nil disables tracing.
	Tracer trace.Tracer

	mu     sync.Mutex
	cursor string
}

// Run drives every worker until ctx is cancelled.
func (r *Runner) Run(ctx context.Context) error {
	if err := r.validate(); err != nil {
		return err
	}
	cfg := r.Config.withDefaults()
	var wg sync.WaitGroup
	for worker := 0; worker < cfg.Workers; worker++ {
		wg.Add(1)
		go func(housekeeper bool) {
			defer wg.Done()
			r.runWorker(ctx, cfg, housekeeper)
		}(worker == 0)
	}
	wg.Wait()
	return nil
}

func (r *Runner) runWorker(ctx context.Context, cfg Config, housekeeper bool) {
	for ctx.Err() == nil {
		processed := r.drain(ctx, cfg)
		if housekeeper {
			r.housekeep(ctx, cfg)
		}
		if processed > 0 {
			continue
		}
		timer := time.NewTimer(cfg.PollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// RunOnce runs one bounded cycle on the calling goroutine: up to MaxPerCycle
// obligations, then housekeeping. It returns how many obligations it
// claimed.
func (r *Runner) RunOnce(ctx context.Context) (int, error) {
	if err := r.validate(); err != nil {
		return 0, err
	}
	cfg := r.Config.withDefaults()
	processed := r.drain(ctx, cfg)
	r.housekeep(ctx, cfg)
	return processed, nil
}

func (r *Runner) validate() error {
	switch {
	case r.Store == nil:
		return errors.New("activation obligation runner: store is required")
	case r.Maintainer == nil:
		return errors.New("activation obligation runner: maintainer is required")
	case r.Config.Owner == "":
		return errors.New("activation obligation runner: lease owner is required")
	}
	return nil
}

// drain settles up to MaxPerCycle obligations and returns how many it claimed.
func (r *Runner) drain(ctx context.Context, cfg Config) int {
	processed := 0
	for processed < cfg.MaxPerCycle && ctx.Err() == nil {
		work, err := r.Store.ClaimActivation(ctx, cfg.Owner, cfg.Lease)
		if err != nil {
			r.recordFailure(ctx, "claim", err, nil)
			return processed
		}
		if work == nil {
			return processed
		}
		processed++
		r.settle(ctx, cfg, *work)
	}
	return processed
}

// housekeep runs one catch-up page, one bounded prune and the census.
func (r *Runner) housekeep(ctx context.Context, cfg Config) {
	if ctx.Err() != nil {
		return
	}
	r.mu.Lock()
	cursor := r.cursor
	r.mu.Unlock()
	page, err := r.Store.CatchUpActivations(ctx, cursor, cfg.CatchUpPageSize)
	if err != nil {
		r.recordFailure(ctx, "catch_up", err, nil)
	} else {
		r.mu.Lock()
		r.cursor = page.NextCursor
		r.mu.Unlock()
		if r.Instruments != nil && page.Inserted > 0 {
			r.Instruments.ActivationObligationCatchUpInserted.Add(ctx, int64(page.Inserted))
		}
		if r.Logger != nil && page.Inserted > 0 {
			r.Logger.InfoContext(ctx, "activation obligation catch-up owed obligations",
				slog.Int("obligations_inserted", page.Inserted),
				slog.Int("scopes_scanned", page.Scanned),
				telemetry.PhaseAttr(telemetry.PhaseReduction))
		}
	}
	pruned, err := r.Store.PruneActivations(ctx, cfg.PruneRetention, cfg.PruneLimit)
	if err != nil {
		r.recordFailure(ctx, "prune", err, nil)
	} else if r.Instruments != nil && pruned > 0 {
		r.Instruments.ActivationObligationPruned.Add(ctx, int64(pruned))
	}
	stats, err := r.Store.ActivationStats(ctx)
	if err != nil {
		r.recordFailure(ctx, "stats", err, nil)
		return
	}
	if r.Instruments != nil {
		for state, count := range stats.ByState {
			r.Instruments.ActivationObligations.Record(ctx, count, metric.WithAttributes(
				attribute.String(telemetry.MetricDimensionStatus, state)))
		}
		r.Instruments.ActivationObligationOldestOpenAge.Record(ctx, stats.OldestOpenAge.Seconds())
	}
}

func (r *Runner) recordOutcome(ctx context.Context, work Obligation, result FinalizeResult) {
	if r.Instruments != nil {
		r.Instruments.ActivationObligationFinalizes.Add(ctx, 1, metric.WithAttributes(
			attribute.String(telemetry.MetricDimensionOutcome, result.Outcome)))
		if result.Woken > 0 {
			r.Instruments.ActivationObligationWoken.Add(ctx, int64(result.Woken))
		}
	}
	if r.Logger == nil {
		return
	}
	attrs := append(telemetry.ScopeAttrs(work.ScopeID, work.GenerationID, ""),
		slog.String("outcome", result.Outcome),
		slog.Int("woken", result.Woken),
		slog.Int64("claim_token", work.LeaseToken),
		telemetry.PhaseAttr(telemetry.PhaseReduction))
	if result.RetryAfter > 0 {
		attrs = append(attrs, slog.Float64("retry_after_seconds", result.RetryAfter.Seconds()))
	}
	r.Logger.LogAttrs(ctx, slog.LevelInfo, "activation obligation finalized", attrs...)
}

func (r *Runner) recordMaintenance(ctx context.Context, elapsed time.Duration, err error) {
	if r.Instruments == nil {
		return
	}
	outcome := "success"
	if err != nil {
		outcome = "error"
	}
	r.Instruments.ActivationObligationMaintenanceDuration.Record(ctx, elapsed.Seconds(),
		metric.WithAttributes(attribute.String(telemetry.MetricDimensionOutcome, outcome)))
}

// recordHeld counts a held maintainer refusal under its own closed reason
// and logs it at INFO: holds are expected after a repository-catalog change
// or before the first whole pass, and clear when the epoch whole pass runs.
// eshu_dp_activation_obligation_oldest_open_age_seconds is the bound to alert
// on (one epoch pass latency plus one lease).
func (r *Runner) recordHeld(ctx context.Context, work Obligation, reason string, err error) {
	if r.Instruments != nil {
		r.Instruments.ActivationObligationFailures.Add(ctx, 1, metric.WithAttributes(
			attribute.String(telemetry.MetricDimensionReason, reason)))
	}
	if r.Logger == nil {
		return
	}
	attrs := append(telemetry.ScopeAttrs(work.ScopeID, work.GenerationID, ""),
		slog.String("reason", reason),
		slog.String("detail", err.Error()),
		slog.Int64("claim_token", work.LeaseToken),
		telemetry.PhaseAttr(telemetry.PhaseReduction))
	r.Logger.LogAttrs(ctx, slog.LevelInfo, "activation obligation held: maintenance refused", attrs...)
}

// activationFailureFinalizeLockTimeout is the failure reason of a Finalize
// whose lock_timeout expired (ErrFinalizeLockTimeout).
const activationFailureFinalizeLockTimeout = "finalize_lock_timeout"

func (r *Runner) recordFailure(ctx context.Context, reason string, err error, work *Obligation) {
	r.recordFailureAt(ctx, slog.LevelError, reason, err, work)
}

// recordFailureAt counts one consumer step failure under reason and logs it
// at level.
func (r *Runner) recordFailureAt(ctx context.Context, level slog.Level, reason string, err error, work *Obligation) {
	if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
		return // shutdown, not a failure
	}
	if r.Instruments != nil {
		r.Instruments.ActivationObligationFailures.Add(ctx, 1, metric.WithAttributes(
			attribute.String(telemetry.MetricDimensionReason, reason)))
	}
	if r.Logger == nil {
		return
	}
	attrs := []slog.Attr{
		log.Err(fmt.Errorf("activation obligation %s: %w", reason, err)),
		telemetry.FailureClassAttr("activation_obligation_" + reason),
		telemetry.PhaseAttr(telemetry.PhaseReduction),
	}
	if work != nil {
		attrs = append(attrs, telemetry.ScopeAttrs(work.ScopeID, work.GenerationID, "")...)
	}
	r.Logger.LogAttrs(ctx, level, "activation obligation step failed", attrs...)
}
