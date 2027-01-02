// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/evaluator"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine/admission/decision"
	gpphase "github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// spanName is the one span every rule-pack domain shares; the domain is a
// bounded attribute, so no per-domain span constant is needed.
const spanName = "reducer.rule_pack"

// Handler executes one CompiledPack end to end for one reducer intent. One
// Handler value serves one pack/domain; the registry builds one per pack in a
// single loop. Every decision the pack makes is routed through core admission
// (AdmissionWriter) before any graph write, and only admitted node, edge, and
// node_properties intents reach the generic Neo4j writers.
type Handler struct {
	Pack       CompiledPack
	Reader     SnapshotReader
	Nodes      NodeWriter
	Edges      EdgeWriter
	Properties PropertyWriter
	// AdmissionWriter persists every decision, admitted or not.
	AdmissionWriter decision.AdmissionDecisionWriter
	// ReadinessLookup gates the run on the pack's readiness phase. A pack that
	// declares a phase fails closed when it is nil.
	ReadinessLookup gpphase.ReadinessLookup
	// PriorGenerationCheck reports whether the scope has an older generation.
	// Nil keeps retract conservative (always retract before write).
	PriorGenerationCheck reducercontract.PriorGenerationCheck
	// PhasePublisher records a pack's declared publish phase after a successful
	// write. A pack that declares publish_phase fails closed when this is nil.
	PhasePublisher gpphase.PhasePublisher
	Tracer         trace.Tracer
	Instruments    *telemetry.Instruments
	Logger         *slog.Logger
	// Clock supplies time for stage timing and decision stamps; nil uses the
	// system clock.
	Clock clock.Clock
}

var _ reducercontract.Handler = Handler{}

// Handle runs the pack for one intent.
func (h Handler) Handle(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	total := h.now()
	domain := string(h.Pack.Domain)
	if intent.Domain != h.Pack.Domain {
		return reducercontract.Result{}, fmt.Errorf("rule pack handler for domain %q does not accept domain %q", domain, intent.Domain)
	}
	if h.Reader == nil || h.AdmissionWriter == nil {
		return reducercontract.Result{}, fmt.Errorf("rule pack domain %s requires a fact reader and an admission writer", domain)
	}
	if h.Tracer != nil {
		var span trace.Span
		ctx, span = h.Tracer.Start(ctx, spanName, trace.WithAttributes(
			attribute.String(telemetry.LogKeyScopeID, intent.ScopeID),
			attribute.String(telemetry.LogKeyGenerationID, intent.GenerationID),
			attribute.String("domain", domain),
		))
		defer span.End()
	}

	start := h.now()
	if err := h.checkReadiness(intent); err != nil {
		h.recordSkip(ctx, "readiness_not_ready", 1)
		return reducercontract.Result{}, err
	}
	skipRetract, err := h.shouldSkipRetract(ctx, intent)
	if err != nil {
		return reducercontract.Result{}, err
	}
	h.recordStage(ctx, "readiness", start)

	start = h.now()
	input, deltaScope, err := h.loadFacts(ctx, intent)
	if err != nil {
		return reducercontract.Result{}, err
	}
	h.recordStage(ctx, "load", start)

	start = h.now()
	res, err := evaluator.EvaluateForScope(h.Pack.Pack, intent.ScopeID, input)
	h.recordStage(ctx, "evaluate", start)
	if err != nil {
		return reducercontract.Result{}, h.evaluateError(ctx, intent, err)
	}

	start = h.now()
	if err := h.admit(ctx, intent, res); err != nil {
		return reducercontract.Result{}, err
	}
	h.recordStage(ctx, "admission", start)

	if !skipRetract {
		if h.Pack.DeltaRetraction != nil {
			deltaScope.addOutputRepos(h.Pack, res)
		}
		start = h.now()
		if err := h.retract(ctx, intent, deltaScope); err != nil {
			return reducercontract.Result{}, err
		}
		h.recordStage(ctx, "retract", start)
	}

	start = h.now()
	written, suppressed, unmatched, err := h.write(ctx, intent, res)
	if err != nil {
		var nr NodesNotReadyError
		if errors.As(err, &nr) {
			h.recordSkip(ctx, "readiness_not_ready", 1)
			return reducercontract.Result{}, err
		}
		h.recordOutput(ctx, "failed", "all", 1)
		return reducercontract.Result{}, err
	}
	h.recordStage(ctx, "write", start)
	if err := h.publishPhase(ctx, intent); err != nil {
		return reducercontract.Result{}, err
	}
	h.recordSkips(ctx, res)
	h.logCompleted(ctx, intent, res, written, suppressed, unmatched, skipRetract, h.now().Sub(total))

	return reducercontract.Result{
		IntentID: intent.IntentID,
		Domain:   h.Pack.Domain,
		Status:   reducercontract.ResultStatusSucceeded,
		EvidenceSummary: fmt.Sprintf("rule pack %s %s: %d decision(s), %d admitted, %d output(s) written, %d suppressed (foreign owner), %d unmatched (no target node)",
			h.Pack.Pack.Metadata.Name, h.Pack.Pack.Metadata.Version,
			res.Stats.Decisions, res.Stats.ByState["admitted"], written, suppressed, unmatched),
		CanonicalWrites: written,
	}, nil
}

// checkReadiness fails closed: a pack that declares a readiness phase never
// runs without a lookup, and a missing or unpublished phase defers the intent
// with the shared non-counting class.
func (h Handler) checkReadiness(intent reducercontract.Intent) error {
	if h.Pack.ReadinessPhase == "" {
		return nil
	}
	notReady := NodesNotReadyError{
		Domain: string(h.Pack.Domain), MissingPhase: string(h.Pack.ReadinessPhase),
		ScopeID: intent.ScopeID, GenerationID: intent.GenerationID,
	}
	if h.ReadinessLookup == nil {
		return fmt.Errorf("rule pack domain %s declares readiness phase %s but has no readiness lookup", h.Pack.Domain, h.Pack.ReadinessPhase)
	}
	if len(h.Pack.ReadinessEntityKeyPrefixes) > 0 {
		scopeID := strings.TrimSpace(intent.ScopeID)
		generationID := strings.TrimSpace(intent.GenerationID)
		if scopeID == "" || generationID == "" {
			return notReady
		}
		for _, prefix := range h.Pack.ReadinessEntityKeyPrefixes {
			key := gpphase.PhaseKey{
				ScopeID:          scopeID,
				AcceptanceUnitID: fmt.Sprintf("%s%s", prefix, scopeID),
				SourceRunID:      generationID,
				GenerationID:     generationID,
				Keyspace:         h.Pack.ReadinessKeyspace,
			}
			if ready, found := h.ReadinessLookup(key, h.Pack.ReadinessPhase); !found || !ready {
				return notReady
			}
		}
		return nil
	}
	state, ok := gpphase.StateForIntentValue(intent, h.Pack.ReadinessKeyspace, h.Pack.ReadinessPhase, h.now())
	if !ok {
		return notReady
	}
	if ready, found := h.ReadinessLookup(state.Key, h.Pack.ReadinessPhase); !found || !ready {
		return notReady
	}
	return nil
}

// publishPhase records the pack's declared canonical-nodes phase after a
// successful write, including an empty generation, so a later edge slice is
// never blocked forever. A pack that declares no publish phase is a no-op.
func (h Handler) publishPhase(ctx context.Context, intent reducercontract.Intent) error {
	if h.Pack.PublishPhase == "" {
		return nil
	}
	if h.PhasePublisher == nil {
		return fmt.Errorf("rule pack domain %s declares publish phase %s but has no phase publisher", h.Pack.Domain, h.Pack.PublishPhase)
	}
	return gpphase.PublishIntentGraphPhase(ctx, h.PhasePublisher, intent, h.Pack.PublishKeyspace, h.Pack.PublishPhase, h.now())
}

// shouldSkipRetract skips the prior-output retract only on the first attempt of
// a scope's first generation, so a retried attempt still cleans a partial write.
// A pack with a keyed edge output never skips: its MERGE on edge_identity_keys
// cannot match an unkeyed edge the same owner wrote before the keys existed
// (an upgrade, or a first-generation replay over pre-upgrade graph state), so
// skipping would leave that legacy edge beside the new keyed one.
func (h Handler) shouldSkipRetract(ctx context.Context, intent reducercontract.Intent) (bool, error) {
	if h.PriorGenerationCheck == nil || intent.AttemptCount > 1 || h.packDeclaresKeyedEdges() {
		return false, nil
	}
	hasPrior, err := h.PriorGenerationCheck(ctx, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return false, fmt.Errorf("check prior generation for rule pack domain %s: %w", h.Pack.Domain, err)
	}
	return !hasPrior, nil
}

// evaluateError turns an evaluator refusal into a typed error. An intent
// collision is a pack authoring defect: it is counted, logged with the pack
// identity, and returned as a terminal typed error rather than dropped.
func (h Handler) evaluateError(ctx context.Context, intent reducercontract.Intent, err error) error {
	if errors.Is(err, evaluator.ErrIntentCollision) {
		h.recordOutput(ctx, "collision", "all", 1)
		h.logger().ErrorContext(ctx, "rule pack intent collision; failing closed",
			slog.String("domain", string(h.Pack.Domain)),
			slog.String("rule_pack", h.Pack.Pack.Metadata.Name),
			slog.String("pack_digest", h.Pack.Digest),
			slog.String(telemetry.LogKeyScopeID, intent.ScopeID),
			slog.String(telemetry.LogKeyGenerationID, intent.GenerationID),
			slog.String("failure_class", IntentCollisionFailureClass),
			slog.Any("error", err))
		return &IntentCollisionError{Domain: string(h.Pack.Domain), Pack: h.Pack.Pack.Metadata.Name, Err: err}
	}
	return fmt.Errorf("evaluate rule pack %s: %w", h.Pack.Pack.Metadata.Name, err)
}

func (h Handler) now() time.Time {
	if h.Clock != nil {
		return h.Clock.Now().UTC()
	}
	return clock.System().Now().UTC()
}

func (h Handler) logger() *slog.Logger {
	if h.Logger != nil {
		return h.Logger
	}
	return slog.Default()
}

func (h Handler) recordStage(ctx context.Context, stage string, since time.Time) {
	if h.Instruments == nil || h.Instruments.RulePackStageDuration == nil {
		return
	}
	h.Instruments.RulePackStageDuration.Record(ctx, h.now().Sub(since).Seconds(), metric.WithAttributes(
		telemetry.AttrDomain(string(h.Pack.Domain)), attribute.String("stage", stage)))
}

func (h Handler) recordOutput(ctx context.Context, outcome, mode string, n int64) {
	if h.Instruments == nil || h.Instruments.RulePackOutputs == nil || n <= 0 {
		return
	}
	h.Instruments.RulePackOutputs.Add(ctx, n, metric.WithAttributes(
		telemetry.AttrDomain(string(h.Pack.Domain)), telemetry.AttrOutcome(outcome), telemetry.AttrResolutionMode(mode)))
}

func (h Handler) recordSkip(ctx context.Context, reason string, n int64) {
	if h.Instruments == nil || h.Instruments.RulePackSkipped == nil || n <= 0 {
		return
	}
	h.Instruments.RulePackSkipped.Add(ctx, n, metric.WithAttributes(
		telemetry.AttrDomain(string(h.Pack.Domain)), telemetry.AttrSkipReason(reason)))
}

// packDeclaresKeyedEdges reports whether any edge output MERGEs on declared
// edge_identity_keys. A keyed MERGE cannot match an edge written before the
// keys existed, so such a pack must always run its same-owner retract.
func (h Handler) packDeclaresKeyedEdges() bool {
	for _, o := range h.Pack.Pack.Outputs {
		if o.Kind == pack.OutputEdge && len(o.EdgeIdentityKeys) > 0 {
			return true
		}
	}
	return false
}
