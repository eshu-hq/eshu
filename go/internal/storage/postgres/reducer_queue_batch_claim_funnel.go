// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/metric"
)

// The funnel composes reducerClaimStaleGateCTEs verbatim (#10863): the
// claim's stale fence is read-only, so the census resolves the same
// exclusion set from the same Go source with no stand-in text to keep in
// step. (Before #10863 the claim embedded the locking sweep UPDATE and
// this file carried read-only stand-ins for its membership.)

// reducerClaimBatchFunnelQuery replays the batch-claim candidate chain
// (reducerClaimBatchCandidateChainCTEs, the same Go source the shipped claim
// composes) and counts each funnel stage in one read-only pass: candidates in,
// the ordered stage drops, the pre-fence representative count, and the
// representatives after the fence. The live-lease fence derives in Go as
// pre_fence - representatives (the candidate CTE's only additional filter is
// the live fence). Because SampleClaimBatchFunnel runs asynchronously
// out-of-band on the periodic Postgres gauge snapshot refresher (#12919)
// without a batch limit or admitted count, over_limit and lock_lost are not
// emitted and candidates == representatives + sum(stage_drops) reconciles
// within a single read-only query snapshot.
//
// The text reuses the claim's $1/$2 placeholders with the same
// meanings (now, domain filter). $3/$4 (lease owner/expiry) are
// unreferenced by the funnel text; the call passes the queue's values so
// placeholder positions stay identical to the shared chain. It takes no locks,
// fetches no payload, and never runs on the synchronous ClaimBatch hot path.
var reducerClaimBatchFunnelQuery = `
-- batch_claim_funnel_counts (#10565 box 6): candidates in, representatives
-- after the fence, and the ordered stage counts drops derive from.
WITH ` + reducerClaimReadinessCTEs() + `,
` + reducerClaimStaleGateCTEs() + `,
` + reducerClaimBatchCandidateChainCTEs() + `
SELECT
    (SELECT count(*) FROM base) AS candidates,
    (SELECT count(*) FROM base WHERE NOT readiness_ok) AS not_ready,
    (SELECT count(*) FROM reps_ranked WHERE same_rn <> 1) AS not_representative,
    (SELECT count(*) FROM reps WHERE same_rn = 1 AND NOT projector_ok) AS projector_drain,
    (SELECT count(*) FROM reps WHERE same_rn = 1 AND projector_ok AND NOT semantic_ok) AS semantic_cap,
    (SELECT count(*) FROM reps WHERE same_rn = 1 AND projector_ok AND semantic_ok) AS pre_fence,
    (SELECT count(*) FROM candidate) AS representatives
-- $3/$4 (lease owner/expiry) are unreferenced by the counts above, but the
-- shared chain keeps the claim's $1..$4 numbering so the text stays verbatim.
-- This tautology types both placeholders: Postgres rejects parameters whose
-- type it cannot infer (42P18), and an unreferenced placeholder has no type.
-- It filters nothing: the bare SELECT returns one row unconditionally.
WHERE ($3::text IS NULL OR $3::text IS NOT NULL)
  AND ($4::timestamptz IS NULL OR $4::timestamptz IS NOT NULL)
`

// batchClaimFunnelCounts is one row of reducerClaimBatchFunnelQuery.
type batchClaimFunnelCounts struct {
	candidates        int64
	notReady          int64
	notRepresentative int64
	projectorDrain    int64
	semanticCap       int64
	preFence          int64
	representatives   int64
}

// ClaimBatchFunnelSample is one read-only snapshot of the batch-claim
// candidate chain returned by ReducerQueue.SampleClaimBatchFunnel. Within the
// single query snapshot, Candidates equals Representatives plus the five stage
// drops (NotReady + NotRepresentative + ProjectorDrain + SemanticCap +
// LiveLeaseFence).
type ClaimBatchFunnelSample struct {
	Candidates        int64
	NotReady          int64
	NotRepresentative int64
	ProjectorDrain    int64
	SemanticCap       int64
	LiveLeaseFence    int64
	Representatives   int64
}

// SampleClaimBatchFunnel executes the read-only batch-claim funnel census
// query out-of-band using this queue's domain filters, lease owner, clock, and
// lease duration, records the resulting candidate/representative histograms
// and five stage drop reasons when Instruments are wired, and returns the
// snapshot counts. It never mutates rows, takes no locks, and is never called
// synchronously by ClaimBatch (#12919).
func (q ReducerQueue) SampleClaimBatchFunnel(ctx context.Context) (ClaimBatchFunnelSample, error) {
	if q.database == nil {
		return ClaimBatchFunnelSample{}, errors.New("sample claim batch funnel: database is nil")
	}
	now := q.now()
	rows, err := q.database.QueryContext(
		ctx,
		reducerClaimBatchFunnelQuery,
		now,
		q.claimDomainFilters(),
		q.LeaseOwner,
		now.Add(q.LeaseDuration),
	)
	if err != nil {
		return ClaimBatchFunnelSample{}, fmt.Errorf("sample claim batch funnel: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return ClaimBatchFunnelSample{}, fmt.Errorf("sample claim batch funnel rows: %w", err)
		}
		return ClaimBatchFunnelSample{}, errors.New("sample claim batch funnel: query returned no rows")
	}
	var counts batchClaimFunnelCounts
	if err := rows.Scan(
		&counts.candidates,
		&counts.notReady,
		&counts.notRepresentative,
		&counts.projectorDrain,
		&counts.semanticCap,
		&counts.preFence,
		&counts.representatives,
	); err != nil {
		return ClaimBatchFunnelSample{}, fmt.Errorf("scan claim batch funnel: %w", err)
	}
	if err := rows.Err(); err != nil {
		return ClaimBatchFunnelSample{}, fmt.Errorf("iterate claim batch funnel: %w", err)
	}
	// live_lease_fence is the only candidate filter the counts query does
	// not name: representatives are the pre-fence set minus the fenced rows.
	sample := ClaimBatchFunnelSample{
		Candidates:        counts.candidates,
		NotReady:          counts.notReady,
		NotRepresentative: counts.notRepresentative,
		ProjectorDrain:    counts.projectorDrain,
		SemanticCap:       counts.semanticCap,
		LiveLeaseFence:    max(counts.preFence-counts.representatives, 0),
		Representatives:   counts.representatives,
	}
	q.recordClaimBatchFunnelSample(ctx, sample)
	return sample, nil
}

// recordClaimBatchFunnelSample emits the funnel histograms and the five stage
// drop reasons from one out-of-band snapshot. over_limit and lock_lost are not
// emitted asynchronously because there is no batch limit or admitted count.
func (q ReducerQueue) recordClaimBatchFunnelSample(ctx context.Context, sample ClaimBatchFunnelSample) {
	inst := q.Instruments
	if inst == nil {
		return
	}
	if inst.BatchClaimCandidates != nil {
		inst.BatchClaimCandidates.Record(ctx, sample.Candidates)
	}
	if inst.BatchClaimRepresentatives != nil {
		inst.BatchClaimRepresentatives.Record(ctx, sample.Representatives)
	}
	if inst.BatchClaimDrops == nil {
		return
	}
	drops := [5]struct {
		reason string
		count  int64
	}{
		{telemetry.BatchClaimDropNotReady, sample.NotReady},
		{telemetry.BatchClaimDropNotRepresentative, sample.NotRepresentative},
		{telemetry.BatchClaimDropProjectorDrain, sample.ProjectorDrain},
		{telemetry.BatchClaimDropSemanticCap, sample.SemanticCap},
		{telemetry.BatchClaimDropLiveLeaseFence, sample.LiveLeaseFence},
	}
	for _, drop := range drops {
		if drop.count <= 0 {
			continue
		}
		inst.BatchClaimDrops.Add(ctx, drop.count, metric.WithAttributes(telemetry.AttrReason(drop.reason)))
	}
}
