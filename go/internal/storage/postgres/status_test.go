// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	statuspkg "github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/semantic"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/vulnerability"
)

func TestStatusStoreReadRawSnapshot(t *testing.T) {
	t.Parallel()

	queryer := &fakeQueryer{
		responses: []fakeRows{
			{
				rows: [][]any{
					{"active", int64(5)},
					{"pending", int64(1)},
					{"completed", int64(4)},
					{"superseded", int64(3)},
					{"failed", int64(1)},
					{"inactive", int64(2)},
				},
			},
			{
				rows: [][]any{
					{"active", int64(5)},
					{"pending", int64(2)},
					{"completed", int64(4)},
					{"superseded", int64(3)},
					{"failed", int64(1)},
					{"inactive", int64(2)},
				},
			},
			{
				rows: [][]any{
					{"scope-1", "generation-b", "active", "snapshot", "fresh snapshot", time.Date(2026, 4, 12, 15, 45, 0, 0, time.UTC), time.Date(2026, 4, 12, 15, 46, 0, 0, time.UTC), nil, "generation-b"},
					{"scope-1", "generation-a", "superseded", "snapshot", "changed files", time.Date(2026, 4, 12, 15, 30, 0, 0, time.UTC), time.Date(2026, 4, 12, 15, 31, 0, 0, time.UTC), time.Date(2026, 4, 12, 15, 40, 0, 0, time.UTC), "generation-b"},
				},
			},
			{
				// The repository selection counts read rides the standard
				// snapshot after the generation transitions (#8454).
				rows: [][]any{
					{"not_listed", "transferred", int64(2)},
					{"selected", "unclassified", int64(5)},
				},
			},
			{
				// One activeWorkSummaryQuery round trip carries the stage
				// counts, domain backlog, queue snapshot, conflict blockage,
				// and latest failure sections (#6794).
				rows: [][]any{
					{"backlog", int64(1), `{"domain":"repository","outstanding_count":3,"in_flight_count":2,"retrying_count":1,"dead_letter_count":0,"failed_count":0,"oldest_outstanding_age_seconds":90.0}`},
					{"backlog", int64(2), `{"domain":"shared-platform","outstanding_count":1,"in_flight_count":1,"retrying_count":0,"dead_letter_count":1,"failed_count":0,"oldest_outstanding_age_seconds":30.0}`},
					{"blockage", int64(1), `{"stage":"reducer","domain":"semantic_entity_materialization","conflict_domain":"code_graph","conflict_key":"scope-1:generation-b:code","blocked_count":2,"oldest_blocked_age_seconds":75.0}`},
					{"failure", int64(1), `{"stage":"reducer","domain":"code_call_materialization","status":"retrying","work_item_id":"work-1","scope_id":"scope-1","generation_id":"generation-b","failure_class":"graph_write_timeout","failure_message":"neo4j execute group timed out after 2s","failure_details":"phase=semantic label=Variable rows=500","updated_at":"2026-04-12T15:59:00+00:00"}`},
					{"queue", int64(1), `{"total_count":9,"outstanding_count":4,"pending_count":1,"in_flight_count":2,"retrying_count":1,"succeeded_count":3,"dead_letter_count":1,"failed_count":0,"provenance_edge_identity_upgrade_applied":true,"provenance_edge_identity_upgrade_required":2,"oldest_outstanding_age_seconds":90.0,"overdue_claim_count":0}`},
					{"stage", int64(1), `{"stage":"projector","status":"pending","count":2}`},
					{"stage", int64(2), `{"stage":"projector","status":"running","count":1}`},
					{"stage", int64(3), `{"stage":"reducer","status":"retrying","count":1}`},
				},
			},
			{
				rows: [][]any{
					{true, 30.0},
				},
			},
			{
				rows: [][]any{
					{int64(2), int64(1), int64(3), 180.0},
				},
			},
			{
				// The stuck-partial scope read rides the standard snapshot
				// after the collector generation dead letters (#10389).
				rows: [][]any{
					{"scope-stuck", []string{"evidence_budget"}, time.Date(2026, 4, 11, 15, 0, 0, 0, time.UTC)},
				},
			},
		},
	}

	store := NewStatusStore(queryer)
	got, err := store.ReadRawSnapshot(context.Background(), time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("ReadRawSnapshot() error = %v, want nil", err)
	}

	wantQueue := statuspkg.QueueSnapshot{
		Total:                                 9,
		Outstanding:                           4,
		Pending:                               1,
		InFlight:                              2,
		Retrying:                              1,
		Succeeded:                             3,
		Failed:                                0,
		DeadLetter:                            1,
		ProvenanceEdgeIdentityUpgradeApplied:  true,
		ProvenanceEdgeIdentityUpgradeRequired: 2,
		OldestOutstandingAge:                  90 * time.Second,
		OverdueClaims:                         0,
	}
	if got.Queue != wantQueue {
		t.Fatalf("ReadRawSnapshot().Queue = %#v, want %#v", got.Queue, wantQueue)
	}
	if got.RepositorySelection.States["selected"] != 5 || got.RepositorySelection.States["not_listed"] != 2 ||
		got.RepositorySelection.Classifications["transferred"] != 2 || len(got.RepositorySelection.Classifications) != 1 {
		t.Fatalf("ReadRawSnapshot().RepositorySelection = %+v, want the counts read surfaced", got.RepositorySelection)
	}
	if !got.ProducerActivity.HasActiveOrPendingGeneration {
		t.Fatal("ReadRawSnapshot().ProducerActivity.HasActiveOrPendingGeneration = false, want true")
	}
	if got.ProducerActivity.LatestGenerationAge != 30*time.Second {
		t.Fatalf("ReadRawSnapshot().ProducerActivity.LatestGenerationAge = %v, want 30s", got.ProducerActivity.LatestGenerationAge)
	}
	if got.LatestQueueFailure == nil {
		t.Fatal("ReadRawSnapshot().LatestQueueFailure = nil, want latest failure")
	}
	if got.LatestQueueFailure.FailureClass != "graph_write_timeout" {
		t.Fatalf("ReadRawSnapshot().LatestQueueFailure.FailureClass = %q, want graph_write_timeout", got.LatestQueueFailure.FailureClass)
	}
	if got.LatestQueueFailure.FailureDetails != "phase=semantic label=Variable rows=500" {
		t.Fatalf("ReadRawSnapshot().LatestQueueFailure.FailureDetails = %q, want graph write details", got.LatestQueueFailure.FailureDetails)
	}
	if got.CollectorGenerationDeadLetters.DeadLetter != 2 {
		t.Fatalf("ReadRawSnapshot().CollectorGenerationDeadLetters.DeadLetter = %d, want 2", got.CollectorGenerationDeadLetters.DeadLetter)
	}
	if got.CollectorGenerationDeadLetters.ReplayRequested != 1 {
		t.Fatalf("ReadRawSnapshot().CollectorGenerationDeadLetters.ReplayRequested = %d, want 1", got.CollectorGenerationDeadLetters.ReplayRequested)
	}
	if got.CollectorGenerationDeadLetters.ReplayAttempts != 3 {
		t.Fatalf("ReadRawSnapshot().CollectorGenerationDeadLetters.ReplayAttempts = %d, want 3", got.CollectorGenerationDeadLetters.ReplayAttempts)
	}
	if got.CollectorGenerationDeadLetters.OldestDeadLetterAge != 3*time.Minute {
		t.Fatalf("ReadRawSnapshot().CollectorGenerationDeadLetters.OldestDeadLetterAge = %v, want 3m", got.CollectorGenerationDeadLetters.OldestDeadLetterAge)
	}
	if len(got.ScopeCounts) != 6 {
		t.Fatalf("ReadRawSnapshot().ScopeCounts len = %d, want 6", len(got.ScopeCounts))
	}
	if got.ScopeActivity.Active != 5 {
		t.Fatalf("ReadRawSnapshot().ScopeActivity.Active = %d, want 5", got.ScopeActivity.Active)
	}
	if got.ScopeActivity.Changed != 2 {
		t.Fatalf("ReadRawSnapshot().ScopeActivity.Changed = %d, want 2", got.ScopeActivity.Changed)
	}
	if got.ScopeActivity.Unchanged != 3 {
		t.Fatalf("ReadRawSnapshot().ScopeActivity.Unchanged = %d, want 3", got.ScopeActivity.Unchanged)
	}
	if got.GenerationHistory.Active != 5 {
		t.Fatalf("ReadRawSnapshot().GenerationHistory.Active = %d, want 5", got.GenerationHistory.Active)
	}
	if got.GenerationHistory.Pending != 2 {
		t.Fatalf("ReadRawSnapshot().GenerationHistory.Pending = %d, want 2", got.GenerationHistory.Pending)
	}
	if got.GenerationHistory.Completed != 4 {
		t.Fatalf("ReadRawSnapshot().GenerationHistory.Completed = %d, want 4", got.GenerationHistory.Completed)
	}
	if got.GenerationHistory.Superseded != 3 {
		t.Fatalf("ReadRawSnapshot().GenerationHistory.Superseded = %d, want 3", got.GenerationHistory.Superseded)
	}
	if got.GenerationHistory.Failed != 1 {
		t.Fatalf("ReadRawSnapshot().GenerationHistory.Failed = %d, want 1", got.GenerationHistory.Failed)
	}
	if got.GenerationHistory.Other != 2 {
		t.Fatalf("ReadRawSnapshot().GenerationHistory.Other = %d, want 2", got.GenerationHistory.Other)
	}
	if len(got.StageCounts) != 3 {
		t.Fatalf("ReadRawSnapshot().StageCounts len = %d, want 3", len(got.StageCounts))
	}
	if len(got.GenerationTransitions) != 2 {
		t.Fatalf("ReadRawSnapshot().GenerationTransitions len = %d, want 2", len(got.GenerationTransitions))
	}
	if got.GenerationTransitions[0].CurrentActiveGenerationID != "generation-b" {
		t.Fatalf("ReadRawSnapshot().GenerationTransitions[0].CurrentActiveGenerationID = %q, want %q", got.GenerationTransitions[0].CurrentActiveGenerationID, "generation-b")
	}
	if len(got.DomainBacklogs) != 2 {
		t.Fatalf("ReadRawSnapshot().DomainBacklogs len = %d, want 2", len(got.DomainBacklogs))
	}
	if got.DomainBacklogs[0].OldestAge != 90*time.Second {
		t.Fatalf("ReadRawSnapshot().DomainBacklogs[0].OldestAge = %v, want %v", got.DomainBacklogs[0].OldestAge, 90*time.Second)
	}
	if got.DomainBacklogs[0].InFlight != 2 {
		t.Fatalf("ReadRawSnapshot().DomainBacklogs[0].InFlight = %d, want 2", got.DomainBacklogs[0].InFlight)
	}
	if len(got.QueueBlockages) != 1 {
		t.Fatalf("ReadRawSnapshot().QueueBlockages len = %d, want 1", len(got.QueueBlockages))
	}
	if got.QueueBlockages[0].ConflictKey != "scope-1:generation-b:code" {
		t.Fatalf("ReadRawSnapshot().QueueBlockages[0].ConflictKey = %q, want conflict key", got.QueueBlockages[0].ConflictKey)
	}
	if got.QueueBlockages[0].OldestAge != 75*time.Second {
		t.Fatalf("ReadRawSnapshot().QueueBlockages[0].OldestAge = %v, want 75s", got.QueueBlockages[0].OldestAge)
	}
	if got.Coordinator != nil {
		t.Fatalf("ReadRawSnapshot().Coordinator = %#v, want nil", got.Coordinator)
	}
	if len(got.SupplyChainStuckPartials) != 1 || got.SupplyChainStuckPartials[0].ScopeID != "scope-stuck" {
		t.Fatalf("ReadRawSnapshot().SupplyChainStuckPartials = %+v, want the stuck scope surfaced", got.SupplyChainStuckPartials)
	}
	if len(got.SupplyChainStuckPartials[0].Causes) != 1 || got.SupplyChainStuckPartials[0].Causes[0] != "evidence_budget" {
		t.Fatalf("ReadRawSnapshot().SupplyChainStuckPartials[0].Causes = %v, want the stuck cause", got.SupplyChainStuckPartials[0].Causes)
	}

	// 29 round trips: the five active-work reads are one statement (#6794),
	// the infra read model state is one more (#6793), the repository
	// selection counts read is one more (#8454), the stuck-partial scope
	// read is one more (#10389), and the #10882 source-pacing latch read is
	// one more. The grouped claimable-signal scan (a 30th) runs only when the
	// per-source leg is configured on the reading process or some latch is
	// engaged (#10882 F3); this fixture has neither, and
	// TestStatusStoreReadRawSnapshotScansSourceSignalsWhenLatchEngaged pins
	// the 30. The #8803 terminal-failure read adds one more only when an
	// enabled collector instance exists; this fixture has none
	// (TestReadCoordinatorSnapshotIncludesTerminalFailures pins the read when
	// one does).
	if len(queryer.queries) != 29 {
		t.Fatalf("QueryContext() call count = %d, want 29", len(queryer.queries))
	}
	for _, want := range []string{
		"FROM ingestion_scopes",
		"FROM scope_generations",
		"latest_generation_age_seconds",
		"JOIN ingestion_scopes",
		"activated_at",
		"superseded_at",
		"FROM fact_work_items",
		"(conflict_domain, conflict_key) IN (SELECT conflict_domain, conflict_key FROM inflight_leases)",
		"failure_details",
		"claim_ecosystem",
		"FROM aws_scan_status",
		"FROM aws_freshness_triggers",
		"recent_failed_runs",
		"workflow_collector_backpressure",
		"last_failure_class",
		"WITH active_scopes AS (",
		"JOIN collector_evidence_summary AS summary",
		"LEFT JOIN LATERAL (",
		"FROM collector_generation_dead_letters",
		"FROM supply_chain_impact_scope_pass_state",
		"FROM semantic_extraction_jobs",
	} {
		joined := strings.Join(queryer.queries, "\n")
		if !strings.Contains(joined, want) {
			t.Fatalf("queries missing %q:\n%s", want, joined)
		}
	}
}

func TestStatusStoreReadRawSnapshotPropagatesQueryErrors(t *testing.T) {
	t.Parallel()

	queryer := &fakeQueryer{
		responses: []fakeRows{
			{err: errors.New("boom")},
		},
	}

	store := NewStatusStore(queryer)
	_, err := store.ReadRawSnapshot(context.Background(), time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC))
	if err == nil {
		t.Fatal("ReadRawSnapshot() error = nil, want non-nil")
	}
	if !strings.Contains(err.Error(), "list scope counts") {
		t.Fatalf("ReadRawSnapshot() error = %q, want prefix context", err)
	}
}

func TestStatusQueriesUseAggregateFilterSyntax(t *testing.T) {
	t.Parallel()

	for name, query := range map[string]string{
		"domainBacklogQuery": domainBacklogQuery,
		"queueSnapshotQuery": queueSnapshotQuery,
	} {
		if !strings.Contains(query, "MIN(COALESCE(reopened_at, created_at))") || !strings.Contains(query, "FILTER") {
			t.Fatalf("%s missing aggregate FILTER placement:\n%s", name, query)
		}
		if strings.Contains(query, "EXTRACT(EPOCH FROM ($1 - MIN(COALESCE(reopened_at, created_at))))\n           FILTER") {
			t.Fatalf("%s uses invalid FILTER placement:\n%s", name, query)
		}
	}
	if !strings.Contains(domainBacklogQuery, "FROM shared_projection_intents") {
		t.Fatalf("domainBacklogQuery missing shared projection intent backlog:\n%s", domainBacklogQuery)
	}
	if !strings.Contains(domainBacklogQuery, "completed_at IS NULL") {
		t.Fatalf("domainBacklogQuery missing pending shared projection filter:\n%s", domainBacklogQuery)
	}
	if !strings.Contains(domainBacklogQuery, "FROM shared_projection_partition_leases") {
		t.Fatalf("domainBacklogQuery missing active shared projection lease source:\n%s", domainBacklogQuery)
	}
	if !strings.Contains(domainBacklogQuery, "lease_expires_at > $1") {
		t.Fatalf("domainBacklogQuery missing active shared projection lease expiry check:\n%s", domainBacklogQuery)
	}
	if !strings.Contains(domainBacklogQuery, "FULL OUTER JOIN shared_projection_active_leases AS active") {
		t.Fatalf("domainBacklogQuery missing lease-only shared projection domain source:\n%s", domainBacklogQuery)
	}
	if !strings.Contains(domainBacklogQuery, "COALESCE(active.in_flight_count, 0) AS in_flight_count") {
		t.Fatalf("domainBacklogQuery missing in-flight shared projection backlog:\n%s", domainBacklogQuery)
	}
	if !strings.Contains(domainBacklogQuery, "SUM(in_flight_count)") {
		t.Fatalf("domainBacklogQuery final HAVING must include in-flight backlog:\n%s", domainBacklogQuery)
	}
	for name, query := range map[string]string{
		"domainBacklogQuery": domainBacklogQuery,
		"queueSnapshotQuery": queueSnapshotQuery,
	} {
		if !strings.Contains(query, "GREATEST(") {
			t.Fatalf("%s must clamp future timestamps to zero age:\n%s", name, query)
		}
	}
}

// TestDomainBacklogQueryBoundsWorkItemsToNonTerminalStatuses guards issue
// #3389. The fact_domain_backlogs aggregate reports only outstanding,
// in-flight, retrying, dead-letter, and failed depth; it has no succeeded
// field and its HAVING clause discards any domain with zero non-terminal work.
// Once the cloud/SaaS collectors inflated fact_work_items, grouping the entire
// (mostly succeeded) active_fact_work_items population by domain regressed
// status/index past the client timeout. The query MUST filter the
// active_fact_work_items source to the non-terminal status set before the
// GROUP BY so the aggregate uses the (stage, domain, status, ...) index instead
// of scanning every succeeded row. Succeeded and superseded rows contribute 0
// to every FILTER and to the HAVING, so the bound is output-identical.
func TestDomainBacklogQueryBoundsWorkItemsToNonTerminalStatuses(t *testing.T) {
	t.Parallel()

	const boundedSource = `  FROM active_fact_work_items
  WHERE status IN ('pending', 'claimed', 'running', 'retrying', 'dead_letter', 'failed')
  GROUP BY domain`
	if !strings.Contains(domainBacklogQuery, boundedSource) {
		t.Fatalf("domainBacklogQuery must bound fact_domain_backlogs to non-terminal statuses before GROUP BY domain so it does not group every succeeded work item:\n%s", domainBacklogQuery)
	}
}

func TestLatestQueueFailureQueryIgnoresInFlightRows(t *testing.T) {
	t.Parallel()

	if strings.Contains(latestQueueFailureQuery, "'claimed'") ||
		strings.Contains(latestQueueFailureQuery, "'running'") {
		t.Fatalf("latestQueueFailureQuery should not treat in-flight heartbeats as latest failures:\n%s", latestQueueFailureQuery)
	}
	if !strings.Contains(latestQueueFailureQuery, "status IN ('retrying', 'failed', 'dead_letter')") {
		t.Fatalf("latestQueueFailureQuery missing retry/terminal filter:\n%s", latestQueueFailureQuery)
	}
}

type fakeQueryer struct {
	responses []fakeRows
	queries   []string
	// args records each call's bind arguments so a test can prove the store
	// actually passes a value through to the query, not merely that a caller
	// set a struct field (#5167 review).
	args [][]any
}

func (q *fakeQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	q.queries = append(q.queries, query)
	q.args = append(q.args, args)
	// The source-pacing status reads (#10882) are additive snapshot
	// sections scripted by their own tests through a dedicated fake; here
	// they must never consume another test's scripted response queue.
	if query == sourceClaimableSignalQuery || query == sourceBackpressureLatchQuery {
		return &fakeRows{}, nil
	}
	if len(q.responses) == 0 {
		if isWorkflowCoordinatorStatusQuery(query) {
			return &fakeRows{}, nil
		}
		if query == awsFreshnessStatusCountsQuery {
			return &fakeRows{}, nil
		}
		if query == awsFreshnessQueuedBacklogQuery {
			return &fakeRows{rows: [][]any{{float64(0), int64(0)}}}, nil
		}
		if isInfraInventoryStatusQuery(query) {
			return &fakeRows{rows: [][]any{{false, int64(0), float64(0)}}}, nil
		}
		if query == vulnerabilitystore.VulnerabilitySourceStatusQuery {
			return &fakeRows{}, nil
		}
		if query == collectorFactEvidenceQuery {
			return &fakeRows{}, nil
		}
		if query == collectorGenerationDeadLetterStatusQuery {
			return &fakeRows{rows: [][]any{{int64(0), int64(0), int64(0), 0.0}}}, nil
		}
		if query == producerActivityQuery {
			return &fakeRows{rows: [][]any{{false, nil}}}, nil
		}
		if query == semanticstore.SemanticExtractionObservabilityQuery {
			return &fakeRows{}, nil
		}
		if query == semanticQueueDepthQuery || query == semanticQueueOldestAgeQuery ||
			strings.Contains(query, "FROM repository_selection_observations") {
			return &fakeRows{}, nil
		}
		return nil, fmt.Errorf("unexpected query: %s", query)
	}

	rows := q.responses[0]
	q.responses = q.responses[1:]
	if rows.err != nil {
		return nil, rows.err
	}
	return &rows, nil
}

type fakeRows struct {
	rows  [][]any
	err   error
	index int
}

func (r *fakeRows) Next() bool {
	return r.index < len(r.rows)
}

func (r *fakeRows) Scan(dest ...any) error {
	if r.index >= len(r.rows) {
		return errors.New("scan called without row")
	}
	row := r.rows[r.index]
	if len(dest) != len(row) {
		return fmt.Errorf("scan destination count = %d, want %d", len(dest), len(row))
	}
	for i := range dest {
		switch target := dest[i].(type) {
		case *string:
			value, ok := row[i].(string)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want string", i, row[i])
			}
			*target = value
		case *bool:
			value, ok := row[i].(bool)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want bool", i, row[i])
			}
			*target = value
		case *int:
			value, ok := row[i].(int64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want int64 for int target", i, row[i])
			}
			*target = int(value)
		case *int64:
			value, ok := row[i].(int64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want int64", i, row[i])
			}
			*target = value
		case *float64:
			value, ok := row[i].(float64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want float64", i, row[i])
			}
			*target = value
		case *sql.NullString:
			switch value := row[i].(type) {
			case nil:
				*target = sql.NullString{}
			case string:
				*target = sql.NullString{String: value, Valid: true}
			default:
				return fmt.Errorf("row[%d] type = %T, want string or nil", i, row[i])
			}
		case *sql.NullFloat64:
			switch value := row[i].(type) {
			case nil:
				*target = sql.NullFloat64{}
			case float64:
				*target = sql.NullFloat64{Float64: value, Valid: true}
			default:
				return fmt.Errorf("row[%d] type = %T, want float64 or nil", i, row[i])
			}
		case *[]byte:
			value, ok := row[i].([]byte)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want []byte", i, row[i])
			}
			*target = value
		case *time.Time:
			value, ok := row[i].(time.Time)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want time.Time", i, row[i])
			}
			*target = value
		case *sql.NullTime:
			switch value := row[i].(type) {
			case nil:
				*target = sql.NullTime{}
			case time.Time:
				*target = sql.NullTime{Time: value, Valid: true}
			default:
				return fmt.Errorf("row[%d] type = %T, want time.Time or nil", i, row[i])
			}
		case *array.StringArray:
			switch value := row[i].(type) {
			case nil:
				*target = array.StringArray{}
			case []string:
				*target = array.StringArray(value)
			case array.StringArray:
				*target = value
			default:
				return fmt.Errorf("row[%d] type = %T, want string array", i, row[i])
			}
		default:
			return fmt.Errorf("unsupported scan target %T", dest[i])
		}
	}
	r.index++
	return nil
}

func (r *fakeRows) Err() error { return nil }

func (r *fakeRows) Close() error { return nil }

// isInfraInventoryStatusQuery matches the infra read model fence-state read
// (inventory.ReadFenceState) that the status snapshot issues.
func isInfraInventoryStatusQuery(query string) bool {
	return strings.Contains(query, "FROM infra_resource_entity_dirty_repos") &&
		strings.Contains(query, "infra_resource_entity_backfill_markers")
}
