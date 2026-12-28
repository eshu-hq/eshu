// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package group

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// WinnersWatermarkNotReadyFailureClass classifies a projection deferred
// because the supply-chain impact canonical winners watermark has not yet
// passed the intent's enqueue time. It is enrolled in the reducer queue's
// non-counting retry classes: the wait is for the winners maintainer, not
// a defect in this intent, so it must not erode the retry budget.
const WinnersWatermarkNotReadyFailureClass = "advisory_group_winners_watermark_not_ready"

// WinnersWatermarkStaleFailureClass classifies the same wait after the
// post-claim deferral has exceeded winnersWatermarkMaxWait. It is
// deliberately not enrolled as non-counting: a watermark stuck that long
// past the first deferral means the maintainer is down, and the intent
// should burn its budget and dead-letter visibly rather than wait in
// silence.
const WinnersWatermarkStaleFailureClass = "advisory_group_winners_watermark_stale"

// winnersWatermarkMaxWait bounds how long one repair cycle defers on the
// winners watermark before the wait starts counting attempts. The clock
// measures post-claim deferral from the first deferral of the cycle, not
// row age from enqueue: pre-claim queue residency consumes nothing (#11075).
// The maintainer ticks on a 30 s cadence, so 30 minutes is 60 missed ticks.
const winnersWatermarkMaxWait = 30 * time.Minute

// winnersFullSweepStallThreshold bounds how long a running bounded full
// winners resweep may go without updating its progress timestamp before the
// handler classifies the hold as stalled_sweep (#12030).
const winnersFullSweepStallThreshold = 10 * time.Minute

// WinnersFullSweepState is the read-only snapshot of the bounded full
// winners resweep singleton (supply_chain_impact_winners_full_sweep,
// migration 371) consulted only when an advisory_group_projection intent
// defers behind a stale watermark (#12030).
type WinnersFullSweepState struct {
	Running             bool
	FullID              int64
	BatchesDone         int64
	UpdatedAt           time.Time
	LastFullCompletedAt time.Time
}

// winnersWatermarkDeferralMarkerPrefix heads the machine-readable deferral
// marker the wait error carries in its failure details. The queue persists
// failure details on every Fail and the claim path reads them back onto the
// next intent, so the marker is the durable memory of when the current
// repair cycle first deferred — the anchor the stale clock measures from.
// A row deferred under an older release carries no marker and starts its
// clock at its first deferral under this code.
const winnersWatermarkDeferralMarkerPrefix = "winners-watermark-deferral: first-deferred-at="

// WinnersReader is the Postgres winners port the handler reads through.
// cmd/reducer wires the storage/postgres canonical winners store.
type WinnersReader interface {
	// QualifyingAdvisoryGroupWinners returns the canonical winners that
	// currently qualify for one advisory group.
	QualifyingAdvisoryGroupWinners(ctx context.Context, groupID string) ([]WinnerRow, error)
	// AdvisoryGroupWinnersWatermark returns when the canonical winners the
	// reader serves were last rebuilt.
	AdvisoryGroupWinnersWatermark(ctx context.Context) (time.Time, error)
	// AdvisoryGroupWinnersFullSweepState returns the current bounded full
	// winners resweep singleton state without mutating the table. Called only
	// when the watermark is behind the intent bound (#12030).
	AdvisoryGroupWinnersFullSweepState(ctx context.Context) (WinnersFullSweepState, error)
}

// Writer is the graph port the handler writes through. cmd/reducer wires
// the storage/cypher AdvisoryGroupWriter; the reconcile is idempotent per
// group, so a retried intent rewrites the same node and edges.
type Writer interface {
	// ReconcileAdvisoryGroup makes the graph match the group's desired
	// state: its AdvisoryGroup node and AFFECTED_BY edges, or no node at
	// all when the group carries no edges.
	ReconcileAdvisoryGroup(ctx context.Context, group Group) (WriteStats, error)
}

// ImpactWriter is the optional graph port for the direct image and workload
// advisory links (#12258). cmd/reducer wires the storage/cypher supply-chain
// writer. It reconciles ContainerImage-[:AFFECTED_BY_IMAGE]-> and
// Workload-[:AFFECTED_BY_WORKLOAD]-> edges to the group's ImageDigests and
// WorkloadIDs, MATCHing every endpoint and fabricating none.
type ImpactWriter interface {
	ReconcileAdvisoryGroupImpactEdges(ctx context.Context, group Group) (WriteStats, error)
}

// Definition returns the registration for the advisory_group_projection
// domain. The handler is attached by the reducer root's domain catalog.
//
// The source layers mirror the supply_chain_impact definition, not
// runtime_declaration_projection's source-declaration-only contract: the
// canonical winners this domain projects are derived from that domain's
// findings, which join source-declared manifests and SBOMs with observed
// scanner and runtime evidence, so the projection inherits both layers.
func Definition() reducercontract.DomainDefinition {
	return reducercontract.DomainDefinition{
		Domain:  reducercontract.DomainAdvisoryGroupProjection,
		Summary: "project qualifying supply-chain impact canonical winners into AdvisoryGroup nodes linked from their Repository by AFFECTED_BY",
		Ownership: reducercontract.OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
		},
		TruthContract: truth.Contract{
			CanonicalKind: "advisory_group",
			SourceLayers: []truth.Layer{
				truth.LayerSourceDeclaration,
				truth.LayerObservedResource,
			},
		},
	}
}

// Handler projects one advisory group per intent from the supply-chain
// impact canonical winners read model into the graph (#10411).
//
// The intent is enqueued after the impact pass that touched the group
// commits, but the winners read model is rebuilt by a maintainer on its
// own cadence. Handle therefore defers until the winners watermark passes
// the intent's enqueue time: reconciling against winners rebuilt before
// the touching pass committed would project the pre-pass state and then
// acknowledge, leaving the graph stale until the group is touched again.
type Handler struct {
	Winners WinnersReader
	Writer  Writer
	// ImpactWriter, when set, also reconciles the group's direct image and
	// workload links after the group write. Nil skips them.
	ImpactWriter ImpactWriter
	// Instruments records the eshu_dp_advisory_group_projection_* signals.
	// A nil Instruments skips the metrics only.
	Instruments *telemetry.Instruments
	// Now supplies the wall clock for the watermark bound and the lag
	// sample. Nil uses time.Now; tests pin it.
	Now func() time.Time
}

// Handle executes one advisory_group_projection intent.
func (h Handler) Handle(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	if intent.Domain != reducercontract.DomainAdvisoryGroupProjection {
		return reducercontract.Result{}, fmt.Errorf("advisory group handler does not accept domain %q", intent.Domain)
	}
	if h.Winners == nil {
		return reducercontract.Result{}, fmt.Errorf("advisory group winners reader is required")
	}
	if h.Writer == nil {
		return reducercontract.Result{}, fmt.Errorf("advisory group writer is required")
	}
	groupIDs := groupIDsFromIntent(intent)
	if len(groupIDs) == 0 {
		return reducercontract.Result{}, fmt.Errorf("advisory group intent carries no %s entity key", EntityKeyPrefix)
	}

	if err := h.awaitWinnersWatermark(ctx, intent, verdictOrigin(groupIDs)); err != nil {
		return reducercontract.Result{}, err
	}

	domain := string(reducercontract.DomainAdvisoryGroupProjection)
	var totals WriteStats
	winnerRows, oversized := 0, 0
	for _, groupID := range groupIDs {
		reconcileStarted := time.Now()
		rows, err := h.Winners.QualifyingAdvisoryGroupWinners(ctx, groupID)
		if err != nil {
			return reducercontract.Result{}, fmt.Errorf("read qualifying advisory group winners: %w", err)
		}
		winnerRows += len(rows)
		group := BuildGroup(groupID, rows)
		if len(group.CVEIDs)+len(group.AdvisoryIDs) > oversizedMemberUnionThreshold {
			oversized++
			h.Instruments.RecordAdvisoryGroupMemberUnionOversized(ctx, domain)
		}

		stats, err := h.Writer.ReconcileAdvisoryGroup(ctx, group)
		h.Instruments.RecordAdvisoryGroupReconcileDuration(ctx, domain, time.Since(reconcileStarted).Seconds())
		if err != nil {
			h.Instruments.RecordAdvisoryGroupReconciled(ctx, domain, telemetry.AdvisoryGroupProjectionOutcomeFailed, 0, 0, 0)
			return reducercontract.Result{}, fmt.Errorf("reconcile advisory group: %w", err)
		}
		if h.ImpactWriter != nil && len(group.Edges) > 0 {
			impactStats, err := h.ImpactWriter.ReconcileAdvisoryGroupImpactEdges(ctx, group)
			if err != nil {
				h.Instruments.RecordAdvisoryGroupReconciled(ctx, domain, telemetry.AdvisoryGroupProjectionOutcomeFailed, 0, 0, 0)
				return reducercontract.Result{}, fmt.Errorf("reconcile advisory group impact edges: %w", err)
			}
			stats.EdgesCreated += impactStats.EdgesCreated
			stats.EdgesDeleted += impactStats.EdgesDeleted
			stats.PropertiesSet += impactStats.PropertiesSet
		}
		outcome := telemetry.AdvisoryGroupProjectionOutcomeProjected
		if len(group.Edges) == 0 {
			outcome = telemetry.AdvisoryGroupProjectionOutcomeDeleted
			if len(rows) > 0 {
				outcome = telemetry.AdvisoryGroupProjectionOutcomeEdgelessWithWinners
			}
		}
		h.Instruments.RecordAdvisoryGroupReconciled(ctx, domain, outcome, stats.EdgesCreated, stats.EdgesDeleted, stats.NodesDeleted)
		totals.NodesCreated += stats.NodesCreated
		totals.NodesDeleted += stats.NodesDeleted
		totals.EdgesCreated += stats.EdgesCreated
		totals.EdgesDeleted += stats.EdgesDeleted
		totals.PropertiesSet += stats.PropertiesSet
	}

	h.Instruments.RecordAdvisoryGroupLag(ctx, domain, h.now().Sub(winnersBoundStart(intent)).Seconds())

	slog.InfoContext(
		ctx, "advisory group projection completed",
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		log.Domain(domain),
		slog.Int("group_count", len(groupIDs)),
		slog.Int("winner_row_count", winnerRows),
		slog.Int("oversized_member_union_count", oversized),
		slog.Int("nodes_created", totals.NodesCreated),
		slog.Int("nodes_deleted", totals.NodesDeleted),
		slog.Int("edges_created", totals.EdgesCreated),
		slog.Int("edges_deleted", totals.EdgesDeleted),
		slog.Int("properties_set", totals.PropertiesSet),
	)

	return reducercontract.Result{
		IntentID: intent.IntentID,
		Domain:   reducercontract.DomainAdvisoryGroupProjection,
		Status:   reducercontract.ResultStatusSucceeded,
		EvidenceSummary: fmt.Sprintf(
			"projected %d advisory groups from %d qualifying winners (edges_created=%d edges_deleted=%d nodes_deleted=%d)",
			len(groupIDs), winnerRows, totals.EdgesCreated, totals.EdgesDeleted, totals.NodesDeleted,
		),
		// CanonicalWrites counts the graph elements this pass created.
		// Deletions converge the cache but are not new canonical truth, so
		// they stay out, matching the per-row write counting of sibling
		// projection handlers.
		CanonicalWrites: totals.NodesCreated + totals.EdgesCreated,
		SubSignals: map[string]float64{
			"groups_projected":             float64(len(groupIDs)),
			"winner_rows":                  float64(winnerRows),
			"edges_created":                float64(totals.EdgesCreated),
			"edges_deleted":                float64(totals.EdgesDeleted),
			"nodes_deleted":                float64(totals.NodesDeleted),
			"oversized_member_union_count": float64(oversized),
		},
	}, nil
}

func (h Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

// winnersBoundStart returns the moment the winners watermark must cover:
// the later of the enqueue and cycle-start timestamps. They are equal for
// a fresh row, and a reopened or retouched row must wait for winners that
// cover the pass that moved the bound, not the original enqueue. A zero
// cycle start falls back to the enqueue, so hand-built intents without a
// claim read keep today's behavior. The lag signal measures from this same
// bound (#10566), so the metric and the deferral can never disagree.
func winnersBoundStart(intent reducercontract.Intent) time.Time {
	if intent.CycleStartedAt.After(intent.EnqueuedAt) {
		return intent.CycleStartedAt
	}
	return intent.EnqueuedAt
}

// awaitWinnersWatermark defers the intent until the canonical winners
// were rebuilt at or after the moment this repair cycle was enqueued. The
// bound is the later of the enqueue and cycle-start timestamps: they are
// equal for a fresh row, and a reopened row must wait for winners that
// cover the pass that reopened it, not the original enqueue. In steady state
// the stale verdict measures post-claim deferral from the cycle's first
// deferral (#11075): a row that waited in queue past the bound still defers
// not_ready on its first evaluation, and only a still-waiting row whose
// anchor is more than winnersWatermarkMaxWait old reads stale. While a bounded
// full winners resweep is running (#12030), the stale anchor advances to
// max(first-deferral, sweep.UpdatedAt), and during post-sweep drain to
// sweep.LastFullCompletedAt (when after first-deferral), so healthy long
// sweeps defer not_ready while post_claim_deferral_seconds stays anchored on
// first-deferral. The producer-stamped first-underlying-data time (#11080) is
// deliberately ignored by the verdict — it stays telemetry/provenance only —
// so every row, stamped or not, reads the same post-claim clock.
func (h Handler) awaitWinnersWatermark(ctx context.Context, intent reducercontract.Intent, origin string) error {
	watermark, err := h.Winners.AdvisoryGroupWinnersWatermark(ctx)
	if err != nil {
		return fmt.Errorf("read advisory group winners watermark: %w", err)
	}
	required := winnersBoundStart(intent)
	if !watermark.Before(required) {
		return nil
	}
	sweep, err := h.Winners.AdvisoryGroupWinnersFullSweepState(ctx)
	if err != nil {
		return fmt.Errorf("read advisory group winners full sweep state: %w", err)
	}
	now := h.now()
	deferralStart, markerLossReason := resolveDeferralStart(intent, now)
	anchor, holdState := evaluateWinnersFullSweepHold(deferralStart, now, sweep)
	stale := now.Sub(anchor) > winnersWatermarkMaxWait
	h.recordWatermarkMarkerLoss(ctx, intent, markerLossReason)
	h.recordWatermarkWait(ctx, intent, origin, required, watermark, now, deferralStart, stale)
	h.recordWatermarkSweepHold(ctx, intent, sweep, holdState, anchor, stale)
	return winnersWatermarkWaitError{
		watermark:       watermark,
		required:        required,
		stale:           stale,
		firstDeferredAt: deferralStart,
		cycleStartedAt:  intent.CycleStartedAt,
	}
}

// evaluateWinnersFullSweepHold classifies the staleness anchor and hold state
// against the bounded full winners resweep singleton (#12030, Option A).
// The returned anchor governs only the stale verdict; callers keep the durable
// deferral marker and post-claim deferral histogram anchored strictly on
// deferralStart (Go clock) so Postgres clock_timestamp() skew can never poison
// future_dated marker checks.
func evaluateWinnersFullSweepHold(deferralStart, now time.Time, sweep WinnersFullSweepState) (anchor time.Time, holdState string) {
	anchor = deferralStart
	switch {
	case sweep.Running:
		if !sweep.UpdatedAt.IsZero() {
			if sweep.UpdatedAt.After(anchor) {
				anchor = sweep.UpdatedAt
			}
			if now.Sub(sweep.UpdatedAt) <= winnersFullSweepStallThreshold {
				return anchor, telemetry.AdvisoryGroupWatermarkSweepHoldActive
			}
			return anchor, telemetry.AdvisoryGroupWatermarkSweepHoldStalled
		}
		return anchor, telemetry.AdvisoryGroupWatermarkSweepHoldStalled
	case !sweep.LastFullCompletedAt.IsZero() && sweep.LastFullCompletedAt.After(deferralStart):
		return sweep.LastFullCompletedAt, telemetry.AdvisoryGroupWatermarkSweepHoldPostSweepDrain
	default:
		return anchor, ""
	}
}

func (h Handler) recordWatermarkSweepHold(
	ctx context.Context,
	intent reducercontract.Intent,
	sweep WinnersFullSweepState,
	holdState string,
	anchor time.Time,
	stale bool,
) {
	if holdState == "" {
		return
	}
	domain := string(reducercontract.DomainAdvisoryGroupProjection)
	h.Instruments.RecordAdvisoryGroupWatermarkSweepHold(ctx, domain, holdState)
	attrs := []any{
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		log.Domain(domain),
		slog.String("hold_state", holdState),
		slog.Int64("full_id", sweep.FullID),
		slog.Int64("batches_done", sweep.BatchesDone),
		slog.Time("deferral_anchor", anchor),
		slog.Bool("stale", stale),
	}
	if !sweep.UpdatedAt.IsZero() {
		attrs = append(attrs, slog.Time("sweep_updated_at", sweep.UpdatedAt))
	}
	if !sweep.LastFullCompletedAt.IsZero() {
		attrs = append(attrs, slog.Time("last_full_completed_at", sweep.LastFullCompletedAt))
	}
	if holdState == telemetry.AdvisoryGroupWatermarkSweepHoldStalled {
		slog.WarnContext(ctx, "advisory group projection watermark wait under stalled winners full sweep", attrs...)
		return
	}
	slog.InfoContext(ctx, "advisory group projection watermark wait under winners full sweep", attrs...)
}

// recordWatermarkWait emits the #11075 wait split for one deferral verdict:
// pre-claim queue residency, post-claim deferral, watermark age and bound
// gap, and the verdict by failure class, attempt bucket, and advisory
// origin (#11080).
func (h Handler) recordWatermarkWait(
	ctx context.Context,
	intent reducercontract.Intent,
	origin string,
	required time.Time,
	watermark time.Time,
	now time.Time,
	deferralStart time.Time,
	stale bool,
) {
	failureClass := WinnersWatermarkNotReadyFailureClass
	if stale {
		failureClass = WinnersWatermarkStaleFailureClass
	}
	// ClaimedAt is the claim row's last_attempt_at, overwritten on every
	// claim, so on retries this is the latest-claim lag, not the first
	// claim's (#11075 Decision 5a).
	claimLag := -1.0
	if intent.ClaimedAt != nil {
		claimLag = intent.ClaimedAt.Sub(winnersBoundStart(intent)).Seconds()
	}
	h.Instruments.RecordAdvisoryGroupWatermarkWait(
		ctx,
		string(reducercontract.DomainAdvisoryGroupProjection),
		failureClass,
		telemetry.AttemptBucketForCount(intent.AttemptCount),
		origin,
		claimLag,
		now.Sub(deferralStart).Seconds(),
		now.Sub(watermark).Seconds(),
		required.Sub(watermark).Seconds(),
	)
}

// groupIDsFromIntent extracts the sorted, de-duplicated advisory group
// ids an intent names. Production intents carry exactly one; the sort
// only fixes the reconcile order for a hand-built multi-key intent.
func groupIDsFromIntent(intent reducercontract.Intent) []string {
	seen := make(map[string]struct{}, len(intent.EntityKeys))
	ids := make([]string, 0, len(intent.EntityKeys))
	for _, key := range intent.EntityKeys {
		groupID, ok := GroupIDFromEntityKey(key)
		if !ok {
			continue
		}
		if _, dup := seen[groupID]; dup {
			continue
		}
		seen[groupID] = struct{}{}
		ids = append(ids, groupID)
	}
	sort.Strings(ids)
	return ids
}

// winnersWatermarkWaitError defers a projection until the winners
// maintainer rebuilds past the intent's enqueue time. Inside the bounded
// post-claim deferral it is an expected wait in the non-counting failure
// class; past the bound it stays retryable but counts attempts, so a dead
// maintainer eventually dead-letters the intent instead of hiding behind
// the wait. The error carries the cycle's first deferral in its failure
// details so the next evaluation keeps measuring from the same anchor.
type winnersWatermarkWaitError struct {
	watermark       time.Time
	required        time.Time
	stale           bool
	firstDeferredAt time.Time
	cycleStartedAt  time.Time
}

func (e winnersWatermarkWaitError) Error() string {
	return fmt.Sprintf(
		"advisory group projection waiting for supply chain impact winners rebuilt at %s to reach the intent enqueue time %s",
		e.watermark.UTC().Format(time.RFC3339), e.required.UTC().Format(time.RFC3339),
	)
}

// FailureDetails renders the durable deferral marker: the human-readable
// wait message the queue already stored, plus the machine-readable first
// deferral the next claim reads back to keep the stale clock anchored to
// the cycle's first deferral (#11075). The queue bounds details at 4096
// bytes; the marker is a fixed-shape two-field line.
func (e winnersWatermarkWaitError) FailureDetails() string {
	return e.Error() + "\n" + winnersWatermarkDeferralMarkerPrefix +
		e.firstDeferredAt.UTC().Format(time.RFC3339Nano) +
		" cycle-started-at=" + e.cycleStartedAt.UTC().Format(time.RFC3339Nano)
}

// Retryable reports that the deferral must re-enter the durable queue.
func (winnersWatermarkWaitError) Retryable() bool { return true }

// ExpectedWait marks the bounded deferral as a designed wait, so the
// reducer records it as deferred at WARN, not failed at ERROR (#8826).
func (e winnersWatermarkWaitError) ExpectedWait() bool { return !e.stale }

// FailureClass returns the queue failure class: the enrolled
// non-counting class inside the bound, the counting stale class past it.
func (e winnersWatermarkWaitError) FailureClass() string {
	if e.stale {
		return WinnersWatermarkStaleFailureClass
	}
	return WinnersWatermarkNotReadyFailureClass
}
