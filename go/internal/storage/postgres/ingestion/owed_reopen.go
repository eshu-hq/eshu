// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"fmt"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion/reopen"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// maintenanceReopenWaveOutcome is what one domain's wave did inside the
// reopen transaction.
type maintenanceReopenWaveOutcome struct {
	Plan         reopen.MaintenanceReopenWavePlan
	Transitioned int64
}

// maintenanceReopenOwedReport collects each domain's owed-set state during
// one reopen transaction so the caller records the gauges and the replayed
// counter only after the transaction commits (a rolled-back pass changes no
// owed row, so it must not move the signals either).
type maintenanceReopenOwedReport struct {
	domains []maintenanceReopenOwedDomainReport
	// replayFlagged counts in-flight items the pass flagged for one replay
	// (#12724), recorded after the commit under the cross_scope_replay
	// requeue reason.
	replayFlagged int64
}

// addReplayFlagged accumulates in-flight items flagged for replay.
func (r *maintenanceReopenOwedReport) addReplayFlagged(n int64) {
	if r == nil {
		return
	}
	r.replayFlagged += n
}

// maintenanceReopenOwedDomainReport is one domain's post-pass owed state.
type maintenanceReopenOwedDomainReport struct {
	Domain       string
	OwedReplayed int
	OwedSize     int
	OldestAge    time.Duration
}

func (r *maintenanceReopenOwedReport) add(domain string, plan reopen.MaintenanceReopenWavePlan, now time.Time) {
	if r == nil {
		return
	}
	r.domains = append(r.domains, maintenanceReopenOwedDomainReport{
		Domain:       domain,
		OwedReplayed: plan.OwedReplayed,
		OwedSize:     len(plan.OwedAfter),
		OldestAge:    reopen.OldestOwedAge(plan.OwedAfter, now),
	})
}

// record emits the owed signals. Call it only after the reopen transaction
// commits. The gauges are recorded for every domain the pass ran, zero
// included, so an operator sees the debt drain to zero.
func (r *maintenanceReopenOwedReport) record(ctx context.Context, instruments *telemetry.Instruments) {
	if r == nil || instruments == nil {
		return
	}
	telemetry.RecordReducerRequeue(ctx, instruments, telemetry.RequeueReasonCrossScopeReplay, r.replayFlagged)
	for _, domain := range r.domains {
		attrs := metric.WithAttributes(attribute.String(telemetry.MetricDimensionDomain, domain.Domain))
		if instruments.MaintenanceReopenOwedReplayed != nil {
			instruments.MaintenanceReopenOwedReplayed.Add(ctx, int64(domain.OwedReplayed), attrs)
		}
		if instruments.MaintenanceReopenOwedPartitions != nil {
			instruments.MaintenanceReopenOwedPartitions.Record(ctx, int64(domain.OwedSize), attrs)
		}
		if instruments.MaintenanceReopenOwedOldestAgeSecs != nil {
			instruments.MaintenanceReopenOwedOldestAgeSecs.Record(ctx, domain.OldestAge.Seconds(), attrs)
		}
	}
}

// runMaintenanceReopenWave runs one relationship domain's bounded reopen wave
// (#11728) inside the caller's reopen transaction: read reopen-attributable
// in-flight, plan over the owed set the caller read (and whose in-flight items
// it flagged for replay, #12724, before listing the succeeded items), reopen
// the admitted items, then record and clear owed rows. Statement order is the ruled lock order:
// fact_work_items rows first, in canonical work item id order, and owed rows
// last (rule L1); the owed INSERT before the owed DELETE (rule L3), each in
// primary-key order. ReopenSucceededBatch updates admitted items in 500-item
// chunks, sorting and locking each chunk in ascending work_item_id COLLATE "C"
// order via FOR NO KEY UPDATE before updating, so L1's row lock order holds
// within and across chunks (#11942 Stage 2A). The targeted reopen
// (targeted.Store.ReopenTargetedMaintenanceWorkItems) follows L1 too. A delete is sent only for keys this transaction read as owed and an
// insert only for keys it read as not owed, so two concurrent passes that
// read the same owed set can never cross on one key.
//
// Every wanted item either transitions or has its partition owed when the
// transaction commits; a rollback changes neither. The whole periodic pass
// (RunDeferredRelationshipMaintenance) also owes every partition its fan-in
// may publish before any memo row commits (#11728 F2,
// backfill/reopen_owed.go), so a failure of this transaction, of a later
// fan-in partition, or of the process after the memo commits still leaves the
// replay owed for the next pass: that pass drops no replay. The targeted pass
// writes the same owed rows before its own memo publish and clears the ones
// it replays in its reopen transaction (#11728 family 1b,
// clearMaintenanceReopenOwed), so this wave replays what a failed targeted
// reopen left. bootstrap-index writes none; its own retry replays (see
// backfill/README.md).
func (s IngestionStore) runMaintenanceReopenWave(
	ctx context.Context,
	domain string,
	listed []reopen.WorkItemRef,
	toReopen []reopen.WorkItemRef,
	owed []reopen.MaintenanceReopenOwedRow,
) (maintenanceReopenWaveOutcome, error) {
	now := s.now()
	var err error
	var inflight map[string]struct{}
	if len(toReopen) > 0 || len(owed) > 0 {
		inflight, err = s.listMaintenanceReopenInFlight(ctx, domain)
		if err != nil {
			return maintenanceReopenWaveOutcome{}, err
		}
		// A row in flight now is not a succeeded candidate, whatever the
		// earlier listing statement saw: drop it so it is counted once.
		listed = withoutWorkItems(listed, inflight)
		toReopen = withoutWorkItems(toReopen, inflight)
	}
	plan := reopen.PlanMaintenanceReopenWave(listed, toReopen, owed, len(inflight), now)
	outcome := maintenanceReopenWaveOutcome{Plan: plan}

	queue := reducerqueue.NewReducerQueue(s.database, "", 0)
	queue.Now = s.Now
	admittedIDs := make([]string, len(plan.Admitted))
	for i, item := range plan.Admitted {
		admittedIDs[i] = item.WorkItemID
	}
	transitioned, err := queue.ReopenSucceededBatch(ctx, admittedIDs, telemetry.RequeueReasonMaintenanceReopen)
	if err != nil {
		return maintenanceReopenWaveOutcome{}, fmt.Errorf("reopen %s work items: %w", domain, err)
	}
	outcome.Transitioned = transitioned
	// Lock-order rule L3: INSERT, then DELETE. The sets are disjoint, so the
	// order does not change the result. It matters for locks: a backfill
	// writer inserts owed keys in sorted order concurrently with this
	// transaction. Deleting k2 first and then waiting to insert k1 < k2
	// would let that writer hold k1 while it waits on the deleted k2 (the ON
	// CONFLICT check waits for an in-progress deleter): a cycle, 40P01. With
	// the insert first, this transaction waits on a backfill writer only in
	// its sorted insert phase, and a DO NOTHING insert takes no lock on a
	// committed row, so the delete phase never waits on one.
	if len(plan.InsertOwed) > 0 {
		scopes, generations := partitionColumns(plan.InsertOwed)
		if _, err := s.database.ExecContext(ctx, reopen.InsertMaintenanceReopenOwedQuery, domain, scopes, generations, now); err != nil {
			return maintenanceReopenWaveOutcome{}, fmt.Errorf("record %s maintenance reopen owed rows: %w", domain, err)
		}
	}
	if len(plan.DeleteOwed) > 0 {
		scopes, generations := partitionColumns(plan.DeleteOwed)
		if _, err := s.database.ExecContext(ctx, reopen.DeleteMaintenanceReopenOwedQuery, domain, scopes, generations); err != nil {
			return maintenanceReopenWaveOutcome{}, fmt.Errorf("clear %s maintenance reopen owed rows: %w", domain, err)
		}
	}
	return outcome, nil
}

func partitionColumns(partitions []backfill.ScopeGenerationPartition) ([]string, []string) {
	scopes := make([]string, len(partitions))
	generations := make([]string, len(partitions))
	for i, partition := range partitions {
		scopes[i] = partition.ScopeID
		generations[i] = partition.GenerationID
	}
	return scopes, generations
}

func (s IngestionStore) listMaintenanceReopenOwed(ctx context.Context, domain string) ([]reopen.MaintenanceReopenOwedRow, error) {
	rows, err := s.database.QueryContext(ctx, reopen.ListMaintenanceReopenOwedQuery, domain)
	if err != nil {
		return nil, fmt.Errorf("list %s maintenance reopen owed rows: %w", domain, err)
	}
	defer func() { _ = rows.Close() }()
	var owed []reopen.MaintenanceReopenOwedRow
	for rows.Next() {
		var row reopen.MaintenanceReopenOwedRow
		if err := rows.Scan(&row.Partition.ScopeID, &row.Partition.GenerationID, &row.OwedSince); err != nil {
			return nil, fmt.Errorf("scan %s maintenance reopen owed row: %w", domain, err)
		}
		owed = append(owed, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list %s maintenance reopen owed rows: %w", domain, err)
	}
	return owed, nil
}

func (s IngestionStore) listMaintenanceReopenInFlight(ctx context.Context, domain string) (map[string]struct{}, error) {
	rows, err := s.database.QueryContext(ctx, reopen.ListMaintenanceReopenInFlightQuery, domain)
	if err != nil {
		return nil, fmt.Errorf("list %s maintenance reopen in-flight: %w", domain, err)
	}
	defer func() { _ = rows.Close() }()
	inflight := map[string]struct{}{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan %s maintenance reopen in-flight: %w", domain, err)
		}
		inflight[id] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list %s maintenance reopen in-flight: %w", domain, err)
	}
	return inflight, nil
}

// withoutWorkItems returns items minus the ids in drop, keeping order.
func withoutWorkItems(items []reopen.WorkItemRef, drop map[string]struct{}) []reopen.WorkItemRef {
	if len(drop) == 0 {
		return items
	}
	kept := make([]reopen.WorkItemRef, 0, len(items))
	for _, item := range items {
		if _, gone := drop[item.WorkItemID]; !gone {
			kept = append(kept, item)
		}
	}
	return kept
}

// relationshipDomainReopenResult is what applyRelationshipDomainReopen did,
// for the caller's span attributes and log line.
type relationshipDomainReopenResult struct {
	Reopened     int
	Parked       int
	OwedReplayed int
	OwedTotal    int
	Transitioned int64
}

// applyRelationshipDomainReopen reopens one relationship domain's gate
// output. A nil skip-set is reachable only from bootstrap-index's standalone
// Reopen* phases: it reopens every gate candidate in listing order and never
// touches the owed set, exactly as before #11728. Every periodic maintenance
// pass hands a non-nil skip-set (RunDeferredRelationshipMaintenance turns the
// engine's nil into an empty set, #11593), runs the bounded wave over the
// owed set, and adds the domain's post-pass owed state to report.
func (s IngestionStore) applyRelationshipDomainReopen(
	ctx context.Context,
	domain string,
	items []reopen.WorkItemRef,
	gateResult reopen.PartitionMemoGateResult,
	skippedPartitions map[backfill.ScopeGenerationPartition]struct{},
	owed []reopen.MaintenanceReopenOwedRow,
	instruments *telemetry.Instruments,
	report *maintenanceReopenOwedReport,
) (relationshipDomainReopenResult, error) {
	var result relationshipDomainReopenResult
	if skippedPartitions == nil {
		queue := reducerqueue.NewReducerQueue(s.database, "", 0)
		queue.Now = s.Now
		ids := make([]string, len(gateResult.ToReopen))
		for i, item := range gateResult.ToReopen {
			ids[i] = item.WorkItemID
		}
		transitioned, err := queue.ReopenSucceededBatch(ctx, ids, telemetry.RequeueReasonMaintenanceReopen)
		if err != nil {
			return relationshipDomainReopenResult{}, fmt.Errorf("reopen %s work items: %w", domain, err)
		}
		result.Reopened = len(gateResult.ToReopen)
		result.Transitioned = transitioned
		return result, nil
	}
	outcome, err := s.runMaintenanceReopenWave(ctx, domain, items, gateResult.ToReopen, owed)
	if err != nil {
		return relationshipDomainReopenResult{}, err
	}
	plan := outcome.Plan
	result.Reopened = len(plan.Admitted)
	result.Parked = plan.Deferred
	result.OwedReplayed = plan.OwedReplayed
	result.OwedTotal = len(plan.OwedAfter)
	result.Transitioned = outcome.Transitioned
	if plan.Deferred > 0 {
		reopen.ReportReopenCircuitBreakerOpen(ctx, domain, len(items), plan, instruments)
	}
	report.add(domain, plan, s.now())
	return result, nil
}

// maintenanceReopenOwedDomains are the relationship domains whose replays the
// owed set carries, in lock-order rule L2 (#11728): every owed writer sends
// deployment_mapping before code_import_repo_edge, the reopen transaction's
// domain order.
var maintenanceReopenOwedDomains = []string{"deployment_mapping", "code_import_repo_edge"}

// recordMaintenanceReopenOwed is the root implementation of
// backfill.Store.RecordReopenOwed (#11728 F2). It inserts one owed row per
// partition for each relationship domain, in domain order, with partitions
// already sorted by (scope_id, generation_id) by the engine. The statement is
// insertMaintenanceReopenOwedQuery: ON CONFLICT DO NOTHING keeps the oldest
// owed_since, and the join through scope_generations drops a generation
// retention already deleted. It only inserts, so it never deletes or locks
// an existing owed row (lock-order rule L4). The database is the engine's
// autocommit handle before the fan-in (site A) or an evidence batch
// transaction (site B).
//
// An owed row for a partition with no succeeded item of the domain is
// harmless: the reopen wave clears an owed row that lists no succeeded item.
func (s IngestionStore) recordMaintenanceReopenOwed(
	ctx context.Context,
	database db.ExecQueryer,
	partitions []backfill.ScopeGenerationPartition,
) error {
	if len(partitions) == 0 {
		return nil
	}
	scopes, generations := partitionColumns(partitions)
	now := s.now()
	for _, domain := range maintenanceReopenOwedDomains {
		if _, err := database.ExecContext(ctx, reopen.InsertMaintenanceReopenOwedQuery, domain, scopes, generations, now); err != nil {
			return fmt.Errorf("record %s maintenance reopen owed rows: %w", domain, err)
		}
	}
	return nil
}

// clearMaintenanceReopenOwed is the root implementation of
// targeted.Store.ClearReopenOwed (#11728 family 1b): one
// reopen.DeleteMaintenanceReopenOwedQuery for domain over partitions on the
// targeted reopen transaction, after that domain's fact_work_items updates.
// The statement's locking subquery takes the owed row locks in primary-key
// order and sees only committed rows, so it never waits on a site A or site
// B insert in flight; it only deletes (the targeted reopen sends no owed
// insert, lock-order rule L3).
func clearMaintenanceReopenOwed(
	ctx context.Context,
	tx db.Transaction,
	domain string,
	partitions []backfill.ScopeGenerationPartition,
) error {
	if len(partitions) == 0 {
		return nil
	}
	scopes, generations := partitionColumns(partitions)
	if _, err := tx.ExecContext(ctx, reopen.DeleteMaintenanceReopenOwedQuery, domain, scopes, generations); err != nil {
		return fmt.Errorf("delete owed rows: %w", err)
	}
	return nil
}
