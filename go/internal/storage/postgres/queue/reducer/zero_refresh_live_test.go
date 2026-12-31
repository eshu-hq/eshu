// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer_test

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/projector/incident"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// openZeroRefreshQueueProofDB routes through the reducer fairness family DSN
// and schema-isolated bootstrap so both the scheduled readiness group (which
// connects to /postgres) and scheduled-storage (which connects to a dedicated
// test database) run this proof cleanly.
func openZeroRefreshQueueProofDB(t *testing.T, ctx context.Context) *sql.DB {
	t.Helper()
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN (or ESHU_POSTGRES_DSN) to run the #12436 zero-refresh queue proof")
	}
	return openCrossScopeReadinessProofDB(t, ctx, dsn)
}

// TestReducerQueueZeroRefreshIntentLive is L8 for #12436 plus the answer to
// the Wave 0B NOT_CHECKED item on activation ordering. The production
// zero-refresh builder's intent (FactID "") enqueues once and a projector
// retry dedupes on work_item_id without a collision error; the claim
// carries EntityKeys=[entity_key], the zero_refresh marker, and the scope's
// source system. The claim does NOT wait for the generation to activate (the
// stale gate fences only older generations), so the runtime's generation
// freshness check is what defers it: it returns ErrGenerationNotYetActive
// for the pending, newer generation and true once it activates.
func TestReducerQueueZeroRefreshIntentLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	db := openZeroRefreshQueueProofDB(t, ctx)

	const scopeID = "pagerduty:account:zero-refresh-queue"
	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	mustExec := func(label, stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
	}
	mustExec("seed scope", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'incident_provider', 'pagerduty', $1, 'pagerduty', $1, $2, $2, 'active', NULL, '{}'::jsonb)`, scopeID, t1)
	mustExec("seed gen-1", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
VALUES ('zrq-gen-1', $1, 'snapshot', $2, $2, $2, 'active', '{}'::jsonb)`, scopeID, t1)
	mustExec("activate gen-1", `UPDATE ingestion_scopes SET active_generation_id = 'zrq-gen-1' WHERE scope_id = $1`, scopeID)
	mustExec("seed pending gen-2", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
VALUES ('zrq-gen-2', $1, 'snapshot', $2, $2, 'pending', '{}'::jsonb)`, scopeID, t1.Add(5*time.Minute))

	scopeValue := scope.IngestionScope{
		ScopeID: scopeID, SourceSystem: "pagerduty", ScopeKind: scope.ScopeKind("incident_provider"),
		CollectorKind: scope.CollectorPagerDuty, PartitionKey: scopeID, PreviousGenerationExists: true,
	}
	generation := scope.ScopeGeneration{ScopeID: scopeID, GenerationID: "zrq-gen-2", ObservedAt: t1.Add(5 * time.Minute)}
	intent, ok := incident.BuildIncidentRoutingReducerIntent(scopeValue, generation, projectorintent.NewFactLookup(nil))
	if !ok || intent.FactID != "" {
		t.Fatalf("zero-refresh intent = %#v, ok = %v; want FactID \"\"", intent, ok)
	}

	queue := reducerqueue.NewReducerQueue(postgres.SQLDB{DB: db}, "zero-refresh-worker", time.Minute)
	first, err := queue.Enqueue(ctx, []projectorintent.ReducerIntent{intent})
	if err != nil || first.Count != 1 {
		t.Fatalf("first Enqueue() = %+v, %v; want Count 1", first, err)
	}
	retry, err := queue.Enqueue(ctx, []projectorintent.ReducerIntent{intent})
	if err != nil || retry.Count != 0 {
		t.Fatalf("retry Enqueue() = %+v, %v; want Count 0 and no collision error", retry, err)
	}
	var rows int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM fact_work_items WHERE stage = 'reducer' AND scope_id = $1`, scopeID).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("reducer rows = %d, %v; want 1", rows, err)
	}

	claimed, ok, err := queue.Claim(ctx)
	if err != nil || !ok {
		t.Fatalf("Claim() = %v, %v; want a claim (the claim does not wait for activation)", ok, err)
	}
	if claimed.Domain != reducercontract.DomainIncidentRoutingMaterialization || claimed.GenerationID != "zrq-gen-2" {
		t.Fatalf("claimed = %+v, want incident_routing_materialization on zrq-gen-2", claimed)
	}
	if !reflect.DeepEqual(claimed.EntityKeys, []string{"incident_routing_materialization:" + scopeID}) {
		t.Fatalf("EntityKeys = %v, want [entity_key]", claimed.EntityKeys)
	}
	if !reducercontract.IsZeroRefresh(claimed.Payload) || claimed.SourceSystem != "pagerduty" {
		t.Fatalf("payload = %v source = %q, want zero_refresh=true and pagerduty", claimed.Payload, claimed.SourceSystem)
	}

	check := pgingestion.NewGenerationFreshnessCheck(postgres.SQLDB{DB: db})
	current, err := check(ctx, scopeID, "zrq-gen-2")
	if current || !errors.Is(err, reducercontract.ErrGenerationNotYetActive) {
		t.Fatalf("freshness(pending gen-2) = %v, %v; want false, ErrGenerationNotYetActive", current, err)
	}
	// Supersede gen-1 before activating gen-2: the partial unique index
	// allows one active generation per scope and checks per row, so a
	// single CASE update trips it mid-statement (23505).
	mustExec("supersede gen-1", `UPDATE scope_generations SET status = 'superseded' WHERE scope_id = $1 AND generation_id = 'zrq-gen-1'`, scopeID)
	mustExec("activate gen-2", `UPDATE scope_generations SET status = 'active' WHERE scope_id = $1 AND generation_id = 'zrq-gen-2'`, scopeID)
	mustExec("point scope at gen-2", `UPDATE ingestion_scopes SET active_generation_id = 'zrq-gen-2' WHERE scope_id = $1`, scopeID)
	if current, err := check(ctx, scopeID, "zrq-gen-2"); err != nil || !current {
		t.Fatalf("freshness(active gen-2) = %v, %v; want true, nil", current, err)
	}
}
