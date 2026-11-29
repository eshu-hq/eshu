// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// maintenanceReopenWaveOutcome is what one domain's wave did inside the
// reopen transaction.
type maintenanceReopenWaveOutcome struct {
	Plan         maintenanceReopenWavePlan
	Transitioned int64
}

// maintenanceReopenOwedReport collects each domain's owed-set state during
// one reopen transaction so the caller records the gauges and the replayed
// counter only after the transaction commits (a rolled-back pass changes no
// owed row, so it must not move the signals either).
type maintenanceReopenOwedReport struct {
	domains []maintenanceReopenOwedDomainReport
}

// maintenanceReopenOwedDomainReport is one domain's post-pass owed state.
type maintenanceReopenOwedDomainReport struct {
	Domain       string
	OwedReplayed int
	OwedSize     int
	OldestAge    time.Duration
}

func (r *maintenanceReopenOwedReport) add(domain string, plan maintenanceReopenWavePlan, now time.Time) {
	if r == nil {
		return
	}
	r.domains = append(r.domains, maintenanceReopenOwedDomainReport{
		Domain:       domain,
		OwedReplayed: plan.OwedReplayed,
		OwedSize:     len(plan.OwedAfter),
		OldestAge:    oldestOwedAge(plan.OwedAfter, now),
	})
}

// record emits the owed signals. Call it only after the reopen transaction
// commits. The gauges are recorded for every domain the pass ran, zero
// included, so an operator sees the debt drain to zero.
func (r *maintenanceReopenOwedReport) record(ctx context.Context, instruments *telemetry.Instruments) {
	if r == nil || instruments == nil {
		return
	}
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
// (#11728) inside the caller's reopen transaction: read the owed set, read
// reopen-attributable in-flight, plan, reopen the admitted items, then clear
// and record owed rows. Statement order is the ruled lock order:
// fact_work_items rows first (canonical work item id order), owed rows last
// (primary-key order). A delete is sent only for keys this transaction read
// as owed and an insert only for keys it read as not owed, so two concurrent
// passes that read the same owed set can never cross on one key.
//
// Every wanted item either transitions or has its partition owed when the
// transaction commits; a rollback changes neither. That closes the drop the
// periodic pass caused by its own memo skip-set. It does not close F2: when
// the backfill fan-in has already committed a partition's memo and this
// transaction then fails, no owed row exists and the next pass sees a memo
// hit, so that replay is still lost. F2 is open and tracked on #11728; its
// fix writes the owed rows before the fan-in can publish a memo.
func (s IngestionStore) runMaintenanceReopenWave(
	ctx context.Context,
	domain string,
	listed []reopenWorkItemRef,
	toReopen []reopenWorkItemRef,
) (maintenanceReopenWaveOutcome, error) {
	owed, err := s.listMaintenanceReopenOwed(ctx, domain)
	if err != nil {
		return maintenanceReopenWaveOutcome{}, err
	}
	now := s.now()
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
	plan := planMaintenanceReopenWave(listed, toReopen, owed, len(inflight), now)
	outcome := maintenanceReopenWaveOutcome{Plan: plan}

	queue := ReducerQueue{database: s.database, Now: s.Now}
	for _, item := range plan.Admitted {
		ok, err := queue.ReopenSucceeded(ctx, item.WorkItemID, telemetry.RequeueReasonMaintenanceReopen)
		if err != nil {
			return maintenanceReopenWaveOutcome{}, fmt.Errorf("reopen %s work items: %w", domain, err)
		}
		if ok {
			outcome.Transitioned++
		}
	}
	if len(plan.DeleteOwed) > 0 {
		scopes, generations := partitionColumns(plan.DeleteOwed)
		if _, err := s.database.ExecContext(ctx, deleteMaintenanceReopenOwedQuery, domain, scopes, generations); err != nil {
			return maintenanceReopenWaveOutcome{}, fmt.Errorf("clear %s maintenance reopen owed rows: %w", domain, err)
		}
	}
	if len(plan.InsertOwed) > 0 {
		scopes, generations := partitionColumns(plan.InsertOwed)
		if _, err := s.database.ExecContext(ctx, insertMaintenanceReopenOwedQuery, domain, scopes, generations, now); err != nil {
			return maintenanceReopenWaveOutcome{}, fmt.Errorf("record %s maintenance reopen owed rows: %w", domain, err)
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

func (s IngestionStore) listMaintenanceReopenOwed(ctx context.Context, domain string) ([]maintenanceReopenOwedRow, error) {
	rows, err := s.database.QueryContext(ctx, listMaintenanceReopenOwedQuery, domain)
	if err != nil {
		return nil, fmt.Errorf("list %s maintenance reopen owed rows: %w", domain, err)
	}
	defer func() { _ = rows.Close() }()
	var owed []maintenanceReopenOwedRow
	for rows.Next() {
		var row maintenanceReopenOwedRow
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
	rows, err := s.database.QueryContext(ctx, listMaintenanceReopenInFlightQuery, domain)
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
func withoutWorkItems(items []reopenWorkItemRef, drop map[string]struct{}) []reopenWorkItemRef {
	if len(drop) == 0 {
		return items
	}
	kept := make([]reopenWorkItemRef, 0, len(items))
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
// output. A nil skip-set (standalone one-shot) reopens every gate candidate
// in listing order and never touches the owed set, exactly as before #11728.
// A non-nil skip-set (the periodic maintenance pass) runs the bounded wave
// over the owed set and adds the domain's post-pass owed state to report.
func (s IngestionStore) applyRelationshipDomainReopen(
	ctx context.Context,
	domain string,
	items []reopenWorkItemRef,
	gateResult reopenPartitionMemoGateResult,
	skippedPartitions map[backfill.ScopeGenerationPartition]struct{},
	instruments *telemetry.Instruments,
	report *maintenanceReopenOwedReport,
) (relationshipDomainReopenResult, error) {
	var result relationshipDomainReopenResult
	if skippedPartitions == nil {
		queue := ReducerQueue{database: s.database, Now: s.Now}
		for _, item := range gateResult.ToReopen {
			// The bool counts actual transitions for the #11615 per-reason
			// counter, emitted by the caller after its own commit point.
			ok, err := queue.ReopenSucceeded(ctx, item.WorkItemID, telemetry.RequeueReasonMaintenanceReopen)
			if err != nil {
				return relationshipDomainReopenResult{}, fmt.Errorf("reopen %s work items: %w", domain, err)
			}
			result.Reopened++
			if ok {
				result.Transitioned++
			}
		}
		return result, nil
	}
	outcome, err := s.runMaintenanceReopenWave(ctx, domain, items, gateResult.ToReopen)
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
		reportReopenCircuitBreakerOpen(ctx, domain, len(items), plan, instruments)
	}
	report.add(domain, plan, s.now())
	return result, nil
}
