// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"go.opentelemetry.io/otel/metric"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossscope"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// ImpactNotReadyFailureClass classifies a deferral of a security alert
// reconciliation that has owned dependency evidence but no impact finding while
// the supply_chain_impact work item of the SAME scope generation is still in
// flight (#8827).
//
// Both domains are enqueued from the same scope generation, and the
// reconciliation can only match an alert once its producer has written an
// impact finding. Unpartitioned single-repo intents share the default
// (scope, scope id) conflict key (#8827), while partitioned org-wide :part:
// intents isolate onto their own conflict domain (#12475). In both cases the
// reconciliation can claim while the producer is pending or retrying (a
// backoff, or a non-counting readiness wait of its own) and used to spend one
// of its counting attempts on a wait it could not avoid. Three such attempts
// made the handler give up and write unmatched rows although impact evidence
// was about to exist.
//
// Registered as a non-counting reducer retry class
// (nonCountingReducerRetryFailureClasses in
// go/internal/storage/postgres/reducer_queue_readiness_sql.go): the claim keeps
// attempt_count for a retrying row in this class. Freezing the count also
// freezes the handler's own cap, so the wait is bounded by ELAPSED TIME
// (crossscope.ProducerReadinessMaxWait, measured from the producer row's
// last-workable time), never by an attempt comparison.
const ImpactNotReadyFailureClass = "security_alert_reconciliation_impact_not_ready"

// Outcomes recorded on eshu_dp_security_alert_reconciliation_impact_wait_total
// and named as impact_wait= on the result summary. The set is closed.
const (
	// ImpactWaitDeferredInFlight means the impact work item of the same scope
	// generation was pending, retrying, claimed, or running inside the bound:
	// the reconciliation deferred with ImpactNotReadyFailureClass (after
	// incrementally persisting any already-final sibling decisions on the same
	// pass without committing waiting alerts). No attempt was spent.
	ImpactWaitDeferredInFlight = "deferred_in_flight"
	// ImpactWaitGaveUpUnmatched means the handler reached its own attempt cap
	// with no impact work in flight and wrote its unmatched decisions anyway.
	ImpactWaitGaveUpUnmatched = "gave_up_unmatched"
	// ImpactWaitGaveUpBoundExceeded means the handler wrote its unmatched
	// decisions at the attempt cap because the in-flight impact work had shown
	// no sign of life for crossscope.ProducerReadinessMaxWait.
	ImpactWaitGaveUpBoundExceeded = "gave_up_bound_exceeded"
	// ImpactWaitProducerSettled means the handler wrote its unmatched decisions
	// on the first run after every supply_chain_impact work item of the same
	// scope generation succeeded (ImpactProducerState.Settled): the producer
	// ran and wrote no finding for the advisory, so the rows are a genuine
	// no-match, not a give-up (#8956, first-run skip #9053). It is never
	// persisted on a row.
	ImpactWaitProducerSettled = "producer_settled"
)

// PersistedImpactWaitOutcomes returns, sorted, the closed set of outcomes a
// persisted reconciliation row may carry as impact_wait_outcome (#8956): the
// two give-up outcomes. A row with no impact_wait_outcome is a genuine
// no-match or a decision that never waited on impact evidence. The query
// surface's OpenAPI enum is pinned to this set.
func PersistedImpactWaitOutcomes() []string {
	return []string{ImpactWaitGaveUpBoundExceeded, ImpactWaitGaveUpUnmatched}
}

// ImpactProducerState counts the supply_chain_impact work items of one scope
// generation by queue status.
type ImpactProducerState struct {
	Pending  int
	Retrying int
	Claimed  int
	Running  int
	// Succeeded counts rows the producer finished successfully.
	Succeeded int
	// Failed counts dead_letter and failed rows: the producer stopped without
	// writing its evidence.
	Failed int
	// Total counts every status, terminal ones included. Zero means no impact
	// work was ever enqueued for the generation.
	Total int
	// NewestInFlightWorkableAt is the latest last-workable time across the
	// in-flight rows: GREATEST(COALESCE(reopened_at, created_at),
	// COALESCE(last_attempt_at, created_at), COALESCE(visible_at, created_at),
	// COALESCE(claim_until, created_at)). It can lie in the future during a
	// retry backoff or a live lease, and is zero when no row is in flight.
	NewestInFlightWorkableAt time.Time
}

// InFlight reports how many impact work items are not yet terminal.
func (s ImpactProducerState) InFlight() int {
	return s.Pending + s.Retrying + s.Claimed + s.Running
}

// Settled reports whether the producer ran to completion: at least one impact
// work item exists for the generation and every one of them succeeded. A
// settled producer that wrote no matching finding makes an unmatched decision a
// genuine no-match (#8956). A dead_letter, failed, superseded, or any other
// non-succeeded row, an in-flight row, or no row at all is not settled.
func (s ImpactProducerState) Settled() bool {
	return s.Total > 0 && s.InFlight() == 0 && s.Succeeded == s.Total
}

// ImpactProducerReadiness reports the state of the supply_chain_impact work of
// one scope generation. An error means the question could not be answered and
// must never be read as ready or not ready. A nil port disables the fence.
type ImpactProducerReadiness interface {
	ImpactProducerState(ctx context.Context, scopeID, generationID string) (ImpactProducerState, error)
}

// impactInFlightError defers the reconciliation, before any write, until the
// impact work of its scope generation drains.
type impactInFlightError struct {
	scopeID      string
	generationID string
	packageID    string
}

func (e impactInFlightError) Error() string {
	subject := ""
	if strings.TrimSpace(e.packageID) != "" {
		subject = " for " + strings.TrimSpace(e.packageID)
	}
	return fmt.Sprintf(
		"security alert reconciliation waiting for supply chain impact work in flight%s in scope %s generation %s",
		subject, e.scopeID, e.generationID,
	)
}

// Retryable reports that the deferral must be retried once the impact work drains.
func (impactInFlightError) Retryable() bool { return true }

// ExpectedWait marks the deferral as a designed wait so the reducer records it
// as deferred at WARN, not failed at ERROR (#8826).
func (impactInFlightError) ExpectedWait() bool { return true }

// FailureClass returns the non-counting readiness class for the queue.
func (impactInFlightError) FailureClass() string { return ImpactNotReadyFailureClass }

// impactWaitDecision is the outcome of resolveImpactWait for one pass.
type impactWaitDecision struct {
	// giveUp is the closed impact_wait outcome when the handler stops waiting
	// and writes its unmatched decisions; empty when it did not give up.
	giveUp string
}

// summarySuffix names the give-up reason on the result summary, empty when the
// handler did not give up.
func (d impactWaitDecision) summarySuffix() string {
	if d.giveUp == "" {
		return ""
	}
	return " impact_wait=" + d.giveUp
}

// subSignals adds the give-up flag to the result's sub signals, which the
// reducer logs as sub_signal_impact_wait_gave_up on the success line, so a
// give-up is findable from the execution log and not only from the WARN line.
// It returns base unchanged when the handler did not give up.
func (d impactWaitDecision) subSignals(base map[string]float64) map[string]float64 {
	if d.giveUp == "" {
		return base
	}
	out := make(map[string]float64, len(base)+1)
	for key, value := range base {
		out[key] = value
	}
	out["impact_wait_gave_up"] = 1
	return out
}

// impactProducerSnapshot is a producer state read before the evidence load;
// ok is false when no early read was taken.
type impactProducerSnapshot struct {
	state ImpactProducerState
	ok    bool
}

// probeImpactProducerBeforeLoad reads the producer state BEFORE the handler
// loads its evidence, on every attempt of an impact-producing intent (#8956
// review, #9053). Settled() read before the load means every impact work item
// committed its findings before the load began (the impact writer commits in
// its own transaction inside Handle and the queue acks succeeded only after
// Handle returns), so the loaded evidence already holds every finding. Read
// after the load, a finding that committed in between would be absent from the
// decisions while the probe reports settled, and the stale unmatched row would
// be published as a genuine no-match. A settled producer writes its genuine
// no-match on the first run (#9053), so the early read cannot wait for the
// cap: every impact-producing pass pays the one probe even when nothing waits
// on impact, and resolveImpactWait performs no second probe when the snapshot
// is present.
func (h SecurityAlertReconciliationHandler) probeImpactProducerBeforeLoad(
	ctx context.Context,
	intent reducercontract.Intent,
) (impactProducerSnapshot, error) {
	if h.ImpactProducerReadiness == nil ||
		!impactProducingSecurityAlertReconciliation(intent) {
		return impactProducerSnapshot{}, nil
	}
	state, err := h.probeImpactProducer(ctx, intent)
	if err != nil {
		return impactProducerSnapshot{}, err
	}
	return impactProducerSnapshot{state: state, ok: true}, nil
}

// probeImpactProducer asks the port for the producer state of the intent's
// scope generation.
func (h SecurityAlertReconciliationHandler) probeImpactProducer(
	ctx context.Context,
	intent reducercontract.Intent,
) (ImpactProducerState, error) {
	state, err := h.ImpactProducerReadiness.ImpactProducerState(ctx, intent.ScopeID, intent.GenerationID)
	if err != nil {
		// A torn connection is the retryable fact_load_transient class, which
		// still counts against the retry budget; every other error is returned
		// as is. Neither is ever converted into the non-counting class: that
		// would retry forever without surfacing.
		return ImpactProducerState{}, fmt.Errorf(
			"check supply chain impact producer readiness: %w", factload.ClassifyFactLoadError(err))
	}
	return state, nil
}

// impactProducerWaitBoundExceeded reports whether the in-flight impact work
// of one scope generation has shown no sign of life for
// crossscope.ProducerReadinessMaxWait (#13034). It is the single owner of
// the 30-minute bound: the early re-wake defer in Handle and
// resolveImpactWait both consult it, never a duplicated literal or
// comparison. A zero anchor is unknown elapsed time, not infinite: the
// bound has not expired. No in-flight work cannot exceed the bound.
func impactProducerWaitBoundExceeded(state ImpactProducerState, now time.Time) bool {
	if state.InFlight() == 0 {
		return false
	}
	anchor := state.NewestInFlightWorkableAt
	if anchor.IsZero() {
		return false
	}
	return now.Sub(anchor) >= crossscope.ProducerReadinessMaxWait
}

// resolveImpactWait decides what a reconciliation with decisions waiting on
// impact evidence does: write immediately when the producer has settled,
// defer without spending an attempt while the impact work of its scope
// generation is in flight inside the bound, defer on the counting path below
// the handler cap, or write at the cap. A settled producer (every impact work
// item succeeded) is already final, so the handler writes its genuine
// no-match on the first run and records producer_settled instead of spending
// its counting defers on a wait nothing can change (#9053); anything else at
// the cap is a visible give-up whose outcome the write persists on the
// waiting rows (#8956). early is the state probeImpactProducerBeforeLoad read
// before the evidence load; when present it is used instead of a second probe,
// so settlement is never read after the load. It returns a zero decision and
// a nil error when nothing waits on impact.
func (h SecurityAlertReconciliationHandler) resolveImpactWait(
	ctx context.Context,
	intent reducercontract.Intent,
	decisions []SecurityAlertReconciliationDecision,
	early impactProducerSnapshot,
) (impactWaitDecision, error) {
	if !hasPendingImpactDecision(intent, decisions) {
		return impactWaitDecision{}, nil
	}
	boundExceeded := false
	probed := false
	var state ImpactProducerState
	if h.ImpactProducerReadiness != nil {
		if early.ok {
			state = early.state
		} else {
			var err error
			if state, err = h.probeImpactProducer(ctx, intent); err != nil {
				return impactWaitDecision{}, err
			}
		}
		probed = true
		if state.InFlight() > 0 {
			now := h.now()
			if !impactProducerWaitBoundExceeded(state, now) {
				h.recordImpactWait(ctx, ImpactWaitDeferredInFlight)
				h.logImpactWait(ctx, slog.LevelInfo,
					"security alert reconciliation deferred: supply chain impact in flight for the same scope generation",
					intent, ImpactWaitDeferredInFlight, state, now)
				return impactWaitDecision{}, impactInFlightError{
					scopeID:      intent.ScopeID,
					generationID: intent.GenerationID,
					packageID:    firstWaitingPackage(decisions),
				}
			}
			boundExceeded = true
		}
	}
	if probed && state.Settled() {
		// The producer ran to completion and wrote no finding that matches:
		// the unmatched rows are a genuine no-match, not a give-up. The
		// producer is final, so this short-circuits the counting defers on
		// every attempt, including the first run (#9053).
		h.recordImpactWait(ctx, ImpactWaitProducerSettled)
		h.logImpactWait(ctx, slog.LevelInfo,
			"security alert reconciliation wrote unmatched decisions after supply chain impact settled with no matching finding",
			intent, ImpactWaitProducerSettled, state, h.now())
		return impactWaitDecision{}, nil
	}
	if intent.AttemptCount < pendingImpactSecurityAlertReconciliationMaxAttempts {
		return impactWaitDecision{}, retryableSecurityAlertReconciliationEvidenceError{
			packageID: firstWaitingPackage(decisions),
		}
	}
	outcome := ImpactWaitGaveUpUnmatched
	if boundExceeded {
		outcome = ImpactWaitGaveUpBoundExceeded
	}
	h.recordImpactWait(ctx, outcome)
	h.logImpactWait(ctx, slog.LevelWarn,
		"security alert reconciliation gave up waiting for impact evidence and wrote unmatched decisions",
		intent, outcome, state, h.now())
	return impactWaitDecision{giveUp: outcome}, nil
}

// hasPendingImpactDecision reports whether any decision waits on impact
// evidence: owned dependency evidence, no impact finding, on an
// impact-producing trigger. It does not look at the attempt count.
func hasPendingImpactDecision(
	intent reducercontract.Intent,
	decisions []SecurityAlertReconciliationDecision,
) bool {
	if !impactProducingSecurityAlertReconciliation(intent) {
		return false
	}
	for _, decision := range decisions {
		if decisionWaitsOnImpactEvidence(decision) {
			return true
		}
	}
	return false
}

// decisionWaitsOnImpactEvidence reports whether one decision is the shape that
// waits on impact evidence: unmatched, with owned dependency evidence and no
// impact evidence. Only such a decision carries a persisted give-up outcome.
func decisionWaitsOnImpactEvidence(decision SecurityAlertReconciliationDecision) bool {
	return decision.Status == SecurityAlertReconciliationUnmatched &&
		strings.TrimSpace(decision.DependencyEvidenceID) != "" &&
		strings.TrimSpace(decision.ImpactEvidenceID) == ""
}

func (h SecurityAlertReconciliationHandler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

func (h SecurityAlertReconciliationHandler) logger() *slog.Logger {
	if h.Logger != nil {
		return h.Logger
	}
	return slog.Default()
}

func (h SecurityAlertReconciliationHandler) recordImpactWait(ctx context.Context, outcome string) {
	if h.Instruments == nil || h.Instruments.SecurityAlertReconciliationImpactWait == nil {
		return
	}
	h.Instruments.SecurityAlertReconciliationImpactWait.Add(ctx, 1, metric.WithAttributes(
		telemetry.AttrDomain(string(reducercontract.DomainSecurityAlertReconciliation)),
		telemetry.AttrOutcome(outcome),
	))
}

// logImpactWait writes the defer (INFO), settled (INFO), or give-up (WARN)
// line. It carries attempt_count and the producer's terminal counts for the
// settled and give-up lines, where the count is live; a non-counting defer
// freezes it, so the defer line reports producer state and elapsed time
// against producer_max_wait instead. The terminal counts are zero when the
// fence is not wired.
func (h SecurityAlertReconciliationHandler) logImpactWait(
	ctx context.Context,
	level slog.Level,
	message string,
	intent reducercontract.Intent,
	outcome string,
	state ImpactProducerState,
	now time.Time,
) {
	attrs := []slog.Attr{
		slog.String(telemetry.LogKeyDomain, string(intent.Domain)),
		slog.String(telemetry.LogKeyScopeID, intent.ScopeID),
		slog.String(telemetry.LogKeyGenerationID, intent.GenerationID),
		slog.String("impact_wait_outcome", outcome),
	}
	if outcome != ImpactWaitDeferredInFlight {
		attrs = append(attrs,
			slog.Int("attempt_count", intent.AttemptCount),
			slog.Int("handler_attempt_cap", pendingImpactSecurityAlertReconciliationMaxAttempts),
			slog.Int("impact_total", state.Total),
			slog.Int("impact_succeeded", state.Succeeded),
			slog.Int("impact_failed", state.Failed),
		)
	} else {
		attrs = append(attrs,
			slog.String(telemetry.LogKeyFailureClass, ImpactNotReadyFailureClass),
			slog.Int("impact_pending", state.Pending),
			slog.Int("impact_retrying", state.Retrying),
			slog.Int("impact_claimed", state.Claimed),
			slog.Int("impact_running", state.Running),
			slog.Duration("producer_max_wait", crossscope.ProducerReadinessMaxWait),
		)
		if !state.NewestInFlightWorkableAt.IsZero() {
			attrs = append(attrs, slog.Duration("producer_elapsed", now.Sub(state.NewestInFlightWorkableAt)))
		}
	}
	h.logger().LogAttrs(ctx, level, message, attrs...)
}
