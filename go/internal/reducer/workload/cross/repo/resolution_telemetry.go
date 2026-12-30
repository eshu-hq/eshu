// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repo

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

const (
	crossRepoEdgeDropReasonForeignOwned = "foreign_owned"

	// DefaultBackwardEvidenceMaxWait bounds how long one repair cycle defers on
	// missing backward_evidence_committed before escalating to the counting
	// CrossRepoBackwardEvidenceStaleFailureClass (#12876). Sized at 2 hours to
	// absorb legitimately slow Phase 1 bootstraps while staying far below the
	// ~24.7h unbounded deferral cliff. Overridable via
	// ESHU_REDUCER_CROSS_REPO_BACKWARD_EVIDENCE_MAX_WAIT.
	DefaultBackwardEvidenceMaxWait = 2 * time.Hour

	// CrossRepoBackwardEvidenceStaleFailureClass classifies a cross-repo
	// resolution whose backward_evidence_committed wait exceeded
	// BackwardEvidenceMaxWait. Deliberately NOT enrolled in
	// nonCountingReducerRetryFailureClasses so stuck deployment_mapping rows
	// burn their retry budget, dead-letter cleanly, and stop freezing
	// downstream EvaluateOwnGate and restrictedBlockingScopesCTE (#12876).
	CrossRepoBackwardEvidenceStaleFailureClass = "cross_repo_backward_evidence_stale"

	// backwardEvidenceDeferralMarkerPrefix heads the machine-readable deferral
	// marker carried in FailureDetails so subsequent claims keep the wait cap
	// anchored to the cycle's first deferral (#12876, mirroring #11075/#11875).
	backwardEvidenceDeferralMarkerPrefix = "backward-evidence-deferral: first-deferred-at="
)

// BackwardEvidenceStaleError fails cross-repo resolution on the counted retry
// path once backward-evidence deferral has exceeded BackwardEvidenceMaxWait.
// It deliberately does not wrap or unwrap BackwardEvidenceNotReadyError so
// errors.As never matches the non-counting deferral class (#6759, #12876).
type BackwardEvidenceStaleError struct {
	ScopeID         string
	GenerationID    string
	Elapsed         time.Duration
	MaxWait         time.Duration
	firstDeferredAt time.Time
	cycleStartedAt  time.Time
}

// Error reports the elapsed backward-evidence wait against the configured cap.
func (e BackwardEvidenceStaleError) Error() string {
	return fmt.Sprintf(
		"backward evidence not committed for scope %s generation %s after %s (bound %s); counting failure toward retry budget",
		e.ScopeID,
		e.GenerationID,
		e.Elapsed.Round(time.Second),
		e.MaxWait,
	)
}

// Retryable opts the expired wait into the ordinary counted retry path.
func (BackwardEvidenceStaleError) Retryable() bool { return true }

// FailureClass returns the unenrolled counting stale class.
func (BackwardEvidenceStaleError) FailureClass() string {
	return CrossRepoBackwardEvidenceStaleFailureClass
}

// FailureDetails preserves the durable deferral marker so subsequent counted
// retries within the same cycle continue observing the expired anchor until
// dead-lettered, while a reopened cycle starts a fresh window.
func (e BackwardEvidenceStaleError) FailureDetails() string {
	if e.firstDeferredAt.IsZero() {
		return e.Error()
	}
	return formatBackwardEvidenceDeferralDetails(e.Error(), e.firstDeferredAt, e.cycleStartedAt)
}

// formatBackwardEvidenceDeferralDetails appends the machine-readable deferral
// marker to message so subsequent claims recover the cycle's first deferral
// timestamp from persisted failure_details.
func formatBackwardEvidenceDeferralDetails(message string, firstDeferredAt, cycleStartedAt time.Time) string {
	return message + "\n" + backwardEvidenceDeferralMarkerPrefix +
		firstDeferredAt.UTC().Format(time.RFC3339Nano) +
		" cycle-started-at=" + cycleStartedAt.UTC().Format(time.RFC3339Nano)
}

// parseBackwardEvidenceDeferralMarker extracts the cycle's first deferral
// timestamp from persisted failure_details when it belongs to cycleStartedAt
// and is not in the future relative to now.
func parseBackwardEvidenceDeferralMarker(details string, cycleStartedAt, now time.Time) (time.Time, bool) {
	idx := strings.Index(details, backwardEvidenceDeferralMarkerPrefix)
	if idx < 0 {
		return time.Time{}, false
	}
	rest := strings.TrimSpace(details[idx+len(backwardEvidenceDeferralMarkerPrefix):])
	fields := strings.Fields(rest)
	if len(fields) != 2 || !strings.HasPrefix(fields[1], "cycle-started-at=") {
		return time.Time{}, false
	}
	first, err := time.Parse(time.RFC3339Nano, fields[0])
	if err != nil {
		return time.Time{}, false
	}
	cycle, err := time.Parse(time.RFC3339Nano, strings.TrimPrefix(fields[1], "cycle-started-at="))
	if err != nil {
		return time.Time{}, false
	}
	if !cycle.UTC().Equal(cycleStartedAt.UTC()) {
		return time.Time{}, false
	}
	if first.After(now) {
		return time.Time{}, false
	}
	return first.UTC(), true
}

// backwardEvidenceMaxWait returns the configured bounded deferral cap, falling
// back to DefaultBackwardEvidenceMaxWait when unset or non-positive.
func (h *CrossRepoRelationshipHandler) backwardEvidenceMaxWait() time.Duration {
	if h.BackwardEvidenceMaxWait > 0 {
		return h.BackwardEvidenceMaxWait
	}
	return DefaultBackwardEvidenceMaxWait
}

// resolveBackwardEvidenceDeferralStart returns the cycle's first deferral
// timestamp (recovered from the prior failure marker when valid for the active
// cycle, otherwise now) along with the cycle start timestamp.
func resolveBackwardEvidenceDeferralStart(claim *resolutionClaim, now time.Time) (time.Time, time.Time) {
	if claim == nil {
		return now, time.Time{}
	}
	if claim.failure != nil {
		if first, ok := parseBackwardEvidenceDeferralMarker(claim.failure.Details, claim.cycleStartedAt, now); ok {
			return first, claim.cycleStartedAt
		}
	}
	return now, claim.cycleStartedAt
}

// recordCrossRepoEdgesDropped records bounded ownership drops by relationship
// type so a broken single-writer attribution premise is visible in metrics
// without changing the established resolved-edge counter's meaning.
func (h *CrossRepoRelationshipHandler) recordCrossRepoEdgesDropped(
	ctx context.Context,
	resolved []relationships.ResolvedRelationship,
) {
	if h.Instruments == nil || len(resolved) == 0 {
		return
	}

	counts := make(map[string]int64)
	for _, relationship := range resolved {
		counts[string(relationship.RelationshipType)]++
	}
	types := make([]string, 0, len(counts))
	for relationshipType := range counts {
		types = append(types, relationshipType)
	}
	sort.Strings(types)
	for _, relationshipType := range types {
		h.Instruments.CrossRepoEdgesDropped.Add(
			ctx,
			counts[relationshipType],
			metric.WithAttributes(
				attribute.String("relationship_type", relationshipType),
				attribute.String("reason", crossRepoEdgeDropReasonForeignOwned),
			),
		)
	}
}

func (h *CrossRepoRelationshipHandler) checkBackwardEvidenceReadiness(
	ctx context.Context,
	scopeID string,
	generationID string,
	start time.Time,
	claim *resolutionClaim,
) error {
	readinessLookup := h.ReadinessLookup
	readinessKey, hasReadinessKey := crossRepoBackwardEvidenceReadinessKey(scopeID, generationID)
	if hasReadinessKey && h.ReadinessPrefetch != nil {
		resolvedLookup, err := h.ReadinessPrefetch(
			ctx,
			[]readiness.PhaseKey{readinessKey},
			readiness.PhaseBackwardEvidenceCommitted,
		)
		if err != nil {
			return fmt.Errorf("prefetch graph projection readiness: %w", err)
		}
		readinessLookup = resolvedLookup
	}
	if hasReadinessKey && readinessLookup == nil {
		slog.WarnContext(
			ctx, "cross-repo readiness lookup not configured; bypassing backward evidence gate",
			log.ScopeID(scopeID),
			log.GenerationID(generationID),
			slog.String("keyspace", string(readiness.KeyspaceCrossRepoEvidence)),
			slog.String("phase", string(readiness.PhaseBackwardEvidenceCommitted)),
		)
	}
	if !hasReadinessKey || readinessLookup == nil {
		return nil
	}
	ready, found := readinessLookup(readinessKey, readiness.PhaseBackwardEvidenceCommitted)
	if found && ready {
		return nil
	}
	inapplicable := false
	if h.BackwardEvidenceInapplicable != nil {
		var err error
		inapplicable, err = h.BackwardEvidenceInapplicable(ctx, scopeID, generationID)
		if err != nil {
			return fmt.Errorf("check backward evidence inapplicable state: %w", err)
		}
	}
	if inapplicable {
		slog.InfoContext(
			ctx, "cross-repo resolution bypassing backward evidence gate: activation obligation inapplicable",
			log.ScopeID(scopeID),
			log.GenerationID(generationID),
			slog.String("reason", "backward_evidence_inapplicable"),
		)
		return nil
	}
	now := h.now()
	firstDeferredAt, cycleStartedAt := resolveBackwardEvidenceDeferralStart(claim, now)
	maxWait := h.backwardEvidenceMaxWait()
	elapsed := now.Sub(firstDeferredAt)
	if elapsed > maxWait {
		slog.WarnContext(
			ctx, "cross-repo resolution backward evidence wait expired",
			log.ScopeID(scopeID),
			log.GenerationID(generationID),
			slog.String("reason", "backward_evidence_wait_expired"),
			slog.Float64("elapsed_seconds", elapsed.Seconds()),
			slog.Float64("max_wait_seconds", maxWait.Seconds()),
		)
		h.recordDuration(ctx, start, scopeID)
		return BackwardEvidenceStaleError{
			ScopeID:         scopeID,
			GenerationID:    generationID,
			Elapsed:         elapsed,
			MaxWait:         maxWait,
			firstDeferredAt: firstDeferredAt,
			cycleStartedAt:  cycleStartedAt,
		}
	}
	slog.InfoContext(
		ctx, "cross-repo resolution gated",
		log.ScopeID(scopeID),
		log.GenerationID(generationID),
		slog.String("reason", "backward_evidence_not_committed"),
	)
	h.recordDuration(ctx, start, scopeID)
	return BackwardEvidenceNotReadyError{
		ScopeID:         scopeID,
		GenerationID:    generationID,
		firstDeferredAt: firstDeferredAt,
		cycleStartedAt:  cycleStartedAt,
	}
}
