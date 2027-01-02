// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/eshu-hq/eshu-sdk/reducer"
	"github.com/eshu-hq/eshu-sdk/reducer/stream"
	contractdomain "github.com/eshu-hq/eshu/go/internal/contract/domain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/reducer"
	"github.com/eshu-hq/eshu/go/internal/runtime/sandbox"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

const maxRetractEvents = 32

// Run executes one claim. It launches the plugin, reads and validates its
// whole NDJSON stream, and only then writes. Any error before the write step
// commits nothing. Once every gate and admission check passes, writes run in a
// fixed order (edge retracts, node retracts, node upserts, edge upserts); each
// write is idempotent under retry, so a writer failure returns a retryable
// ErrWrite and a retry converges.
func (h *Host) Run(ctx context.Context, in Input) (result Result, err error) {
	start := h.clock.Now()
	ctx, span := h.tracer.Start(ctx, "reducer.extension.run", trace.WithAttributes(
		attribute.String("eshu.component.id", h.producer.ID),
		attribute.String("eshu.component.version", h.producer.Version),
		attribute.String("eshu.reducer.domain", in.Claim.Domain),
		attribute.String("eshu.scope.kind", in.Claim.Scope.Kind),
		attribute.Int("eshu.claim.attempt", in.Claim.Attempt),
	))
	defer func() {
		outcome := runOutcome(err)
		h.inst.runs.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", outcome)))
		h.inst.duration.Record(ctx, h.clock.Now().Sub(start).Seconds())
		span.SetAttributes(attribute.String("eshu.reducer.outcome", outcome))
		level, msg := slog.LevelInfo, "reducer extension claim finished"
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, outcome)
			level = slog.LevelWarn
		}
		h.logger.Log(ctx, level, msg,
			slog.String("component_id", h.producer.ID), slog.String("domain", in.Claim.Domain),
			slog.String("scope_id", in.Claim.Scope.ID), slog.String("generation_id", in.Claim.GenerationID),
			slog.String("outcome", outcome), slog.Int("admitted", result.Admitted),
			slog.Int("committed", result.Committed), slog.Int("unrouted", result.Unrouted),
			slog.Any("error", err))
		span.End()
	}()

	claim, request, err := h.prepare(in)
	if err != nil {
		return Result{}, err
	}
	binding := claimBinding{Domain: claim.Domain, ScopeKind: claim.Scope.Kind}
	if err := h.gate.check(StageActivation, h.producer, binding, manifestRefs(h.cfg.Manifest), h.clock.Now()); err != nil {
		return Result{}, err
	}

	intents, terminal, err := h.invoke(ctx, claim, request)
	if terminal != nil {
		// Replay is observability of the run that happened, independent of
		// whether the claim later commits.
		h.replayer.Replay(ctx, collectorTelemetry(terminal.Telemetry))
	}
	if err != nil {
		return Result{}, err
	}
	result.State = terminal.State
	if terminal.State != reducer.StateComplete {
		return result, &PluginFailedError{State: terminal.State}
	}
	recordRetractionKeys(span, intents)

	plan, err := buildPlan(planConfig{
		Producer: h.producer, ScopeID: claim.Scope.ID, GenerationID: claim.GenerationID, Ceiling: in.InputTruthCeiling,
	}, intents)
	if err != nil {
		return result, err
	}
	// Emission gate: a fresh grant read and a fresh clock, after the stream is
	// fully read and before any writer runs.
	if err := h.gate.check(StageEmission, h.producer, binding, usedRefs(intents), h.clock.Now()); err != nil {
		return result, err
	}
	result.Admitted = plan.Admitted
	if err := h.write(ctx, plan); err != nil {
		return result, err
	}
	result.Committed, result.Unrouted = plan.counts()
	h.inst.recordIntents(ctx, plan)
	return result, nil
}

// prepare validates the claim and builds the request bytes.
func (h *Host) prepare(in Input) (reducer.Claim, []byte, error) {
	claim := in.Claim
	if claim.ComponentID != h.producer.ID {
		return claim, nil, fmt.Errorf("%w: claim component %q is not the host's component", ErrConfig, claim.ComponentID)
	}
	if _, err := contractdomain.ParseDomain(claim.Domain); err == nil {
		return claim, nil, fmt.Errorf("%w: %q", ErrBuiltinDomain, claim.Domain)
	}
	claim = h.requestTimeout(claim, h.clock.Now())
	req := reducer.Request{
		ProtocolVersion: reducer.ProtocolVersionV1Alpha1,
		GrantID:         h.producer.ID + "@" + h.producer.Version,
		Claim:           claim,
		Facts:           in.Facts,
		Quotas:          h.quotas,
		Contract:        h.contract,
	}
	if err := req.Validate(); err != nil {
		return claim, nil, fmt.Errorf("%w: %w", ErrConfig, err)
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return claim, nil, fmt.Errorf("%w: encode request: %w", ErrConfig, err)
	}
	if int64(len(raw)) > stream.DefaultMaxRequestBytes {
		return claim, nil, fmt.Errorf("%w: request is %d bytes, above the %d byte limit", ErrConfig, len(raw), stream.DefaultMaxRequestBytes)
	}
	return claim, raw, nil
}

// invoke launches the plugin and reads its stream. The returned terminal is
// non-nil whenever a structurally valid terminal frame was read, so telemetry
// replay does not depend on the later commit outcome. The intents are
// uncommitted until Run finishes its gates.
func (h *Host) invoke(ctx context.Context, claim reducer.Claim, request []byte) ([]reducer.Intent, *stream.Terminal, error) {
	remaining := claim.Deadline.Sub(h.clock.Now())
	if remaining <= 0 {
		return nil, nil, fmt.Errorf("%w: claim deadline has already passed", ErrExecutionTimeout)
	}
	runCtx, cancel := context.WithTimeout(ctx, remaining)
	defer cancel()
	stdout := sandbox.NewLimitedBuffer(h.stdoutLimit())
	stderr := sandbox.NewLimitedBuffer(stderrCountLimit)
	runErr := h.cfg.Runner.Run(runCtx, request, stdout, stderr)
	if stdout.Truncated() {
		return nil, nil, fmt.Errorf("%w: plugin wrote %d bytes, limit %d", ErrStdoutLimit, stdout.Total(), stdout.Limit())
	}
	if runErr != nil {
		if errors.Is(runErr, ErrConfig) {
			return nil, nil, runErr
		}
		if runCtx.Err() != nil {
			return nil, nil, fmt.Errorf("%w: %w", ErrExecutionTimeout, runCtx.Err())
		}
		h.logger.WarnContext(ctx, "reducer extension plugin exited with an error",
			slog.String("component_id", h.producer.ID),
			slog.Int64("stderr_bytes", stderr.Total()), slog.Bool("stderr_truncated", stderr.Truncated()))
		return nil, nil, fmt.Errorf("%w: %w", ErrLaunch, runErr)
	}
	var intents []reducer.Intent
	terminal, err := stream.Read(ctx, bytes.NewReader(stdout.Bytes()), stream.ReadOptions{
		MaxFrameBytes: h.frameLimit(), ExpectedClaim: &claim, Quotas: &h.quotas, Contract: &h.contract,
	}, func(in reducer.Intent) error {
		intents = append(intents, in)
		return nil
	}, nil)
	if err != nil {
		return nil, nil, classifyStreamError(err)
	}
	return intents, &terminal, nil
}

// usedRefs lists every surface the emitted intents actually touch, endpoints
// and subjects included.
func usedRefs(intents []reducer.Intent) []surfaceRef {
	var refs []surfaceRef
	label := func(name string) { refs = append(refs, surfaceRef{reducercontract.ReducerSurfaceLabel, name}) }
	for _, in := range intents {
		switch typed := in.(type) {
		case reducer.NodeIntent:
			label(typed.Label)
		case reducer.EdgeIntent:
			refs = append(refs, surfaceRef{reducercontract.ReducerSurfaceEdgeType, typed.RelType})
			label(typed.From.Label)
			label(typed.To.Label)
		case reducer.FindingIntent:
			refs = append(refs, surfaceRef{reducercontract.ReducerSurfaceFindingKind, typed.Kind})
			label(typed.Subject.Label)
		}
	}
	return refs
}

// recordRetractionKeys attaches retraction keys to the span as events. The key
// is plugin-supplied free text, so it appears in spans and logs only and is
// never a metric label. Events are capped so a large claim cannot bloat a span.
func recordRetractionKeys(span trace.Span, intents []reducer.Intent) {
	events := 0
	for _, in := range intents {
		meta := in.Meta()
		if meta.Op != reducer.OpRetract {
			continue
		}
		if events == maxRetractEvents {
			span.AddEvent("retract.truncated")
			return
		}
		span.AddEvent("retract", trace.WithAttributes(
			attribute.String("eshu.retraction_key", meta.RetractionKey),
			attribute.String("eshu.intent.type", string(in.IntentType()))))
		events++
	}
}
