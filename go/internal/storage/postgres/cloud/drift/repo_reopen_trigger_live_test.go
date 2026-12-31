// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package drift

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// driftRepoReopenFingerprintsDDL is the frozen pre-squash 434 DDL,
// re-applied verbatim below to prove idempotency against the baseline
// catalog (Wave 2A folded 434 into 001_baseline.sql).
const driftRepoReopenFingerprintsDDL = `CREATE TABLE IF NOT EXISTS config_state_drift_repo_reopen_fingerprints (
    scope_id TEXT PRIMARY KEY
        REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    generation_id TEXT NOT NULL,
    config_fingerprint TEXT NOT NULL,
    backend_targets JSONB NOT NULL DEFAULT '[]'::jsonb,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);`

func openRepoReopenLiveTestDB(t *testing.T) (context.Context, *sql.DB, string) {
	t.Helper()
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		dsn = identitySupportProofDSN(t)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	database, targetDSN := openReducerFairnessDBWithSchema(t, ctx, dsn)
	return ctx, database, targetDSN
}

func seedLiveRepoScope(t *testing.T, ctx context.Context, database *sql.DB, scopeID, repoID, genID, commitSHA, localPath string, files []driftOverlayFile) {
	t.Helper()
	now := time.Now().UTC()
	exec := func(what, stmt string, args ...any) {
		t.Helper()
		if _, err := database.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	exec("seed repo scope", `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'repository', 'git', $2, 'git', $2, $3, $3, 'active', $4, '{}'::jsonb)
ON CONFLICT (scope_id) DO NOTHING`, scopeID, repoID, now, genID)
	exec("supersede prior active generation", `
UPDATE scope_generations SET status = 'superseded' WHERE scope_id = $1 AND status = 'active'`, scopeID)
	exec("seed full generation", `
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, source_commit_sha, observed_at, ingested_at, activated_at, status, payload)
VALUES ($1, $2, 'sync', $3, $4, $4, $4, 'active', '{}'::jsonb)`, genID, scopeID, commitSHA, now)
	exec("point repo active gen", `UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, scopeID, genID)
	exec("seed repository fact", `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, 'repository', fact_domain_family('repository'), $4, 'git', $4, $5, $5, $6::jsonb)`,
		"fact-"+genID+"-repo", scopeID, genID, "repository:"+repoID, now, fmt.Sprintf(`{"repo_id":%q,"local_path":%q}`, repoID, localPath))
	for _, f := range files {
		exec("seed file "+f.factID, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ($1, $2, $3, 'file', fact_domain_family('file'), $4, 'git', $4, $5, $5, $6, $7::jsonb)`,
			f.factID, scopeID, genID, f.stableKey, now, f.tombstone, f.payload)
	}
}

func seedLiveStateScope(t *testing.T, ctx context.Context, database *sql.DB, bucket, key, stateGenID string) (string, string) {
	t.Helper()
	now := time.Now().UTC()
	stateScope, err := scope.NewTerraformStateSnapshotScope("", "s3", "s3://"+bucket+"/"+key, nil)
	if err != nil {
		t.Fatalf("NewTerraformStateSnapshotScope error = %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'state_snapshot', 'terraform-state', $1, 'terraform-state', $1, $2, $2, 'active', $3, '{}'::jsonb)`,
		stateScope.ScopeID, now, stateGenID); err != nil {
		t.Fatalf("seed state scope %s: %v", stateScope.ScopeID, err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
VALUES ($1, $2, 'snapshot', $3, $3, $3, 'active', '{}'::jsonb)`, stateGenID, stateScope.ScopeID, now); err != nil {
		t.Fatalf("seed state generation %s: %v", stateGenID, err)
	}
	intent := runtime.ReducerIntent{
		ScopeID:      stateScope.ScopeID,
		GenerationID: stateGenID,
		Domain:       reducer.DomainConfigStateDrift,
		Reason:       "seed",
		SourceSystem: "test",
	}
	return stateScope.ScopeID, reducerqueue.ReducerWorkItemID(intent)
}

func readWorkItemStateLive(t *testing.T, ctx context.Context, database *sql.DB, workItemID string) (status string, flagged bool, reason sql.NullString) {
	t.Helper()
	if err := database.QueryRowContext(ctx,
		`SELECT status, cross_scope_replay_required, last_requeue_reason FROM fact_work_items WHERE work_item_id = $1`,
		workItemID,
	).Scan(&status, &flagged, &reason); err != nil {
		t.Fatalf("read work item %s: %v", workItemID, err)
	}
	return status, flagged, reason
}

func canonicalReadSampleCount(rm metricdata.ResourceMetrics) uint64 {
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_terraform_backend_canonical_read_duration_seconds" {
				continue
			}
			hist, ok := m.Data.(metricdata.Histogram[float64])
			if !ok {
				continue
			}
			var total uint64
			for _, dp := range hist.DataPoints {
				total += dp.Count
			}
			return total
		}
	}
	return 0
}

func TestConfigStateDriftRepoReopenTriggerLifecycleAndExplainLive(t *testing.T) {
	ctx, database, _ := openRepoReopenLiveTestDB(t)

	// 1. Migration 434 DDL idempotency, survival across generation prune, and CASCADE on scope delete.
	if _, err := database.ExecContext(ctx, driftRepoReopenFingerprintsDDL); err != nil {
		t.Fatalf("re-run migration 434 DDL failed: %v", err)
	}

	now := time.Now().UTC()
	const cascadeRepo = "repo:github.com/example/cascade"
	if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload)
VALUES ($1, 'repository', 'git', 'cascade', 'git', 'cascade', $2, $2, 'active', '{}'::jsonb)`, cascadeRepo, now); err != nil {
		t.Fatalf("seed cascade scope: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
VALUES ('cascade-old', $1, 'sync', $2, $2, 'superseded', '{}'::jsonb), ('cascade-cur', $1, 'sync', $2, $2, 'active', '{}'::jsonb)`, cascadeRepo, now); err != nil {
		t.Fatalf("seed cascade generations: %v", err)
	}
	if _, err := database.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = 'cascade-cur' WHERE scope_id = $1`, cascadeRepo); err != nil {
		t.Fatalf("activate cascade-cur: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO config_state_drift_repo_reopen_fingerprints (scope_id, generation_id, config_fingerprint, backend_targets, updated_at)
VALUES ($1, 'cascade-old', 'fp-1', '[{"scope_id":"s1","backend_kind":"s3","locator_hash":"h1"}]'::jsonb, $2)`, cascadeRepo, now); err != nil {
		t.Fatalf("seed fingerprint row: %v", err)
	}
	if _, err := database.ExecContext(ctx, `DELETE FROM scope_generations WHERE generation_id = 'cascade-old'`); err != nil {
		t.Fatalf("delete old generation: %v", err)
	}
	var count int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM config_state_drift_repo_reopen_fingerprints WHERE scope_id = $1`, cascadeRepo).Scan(&count); err != nil || count != 1 {
		t.Fatalf("fingerprint count after pruning old generation = (%d, %v), want (1, nil)", count, err)
	}
	if _, err := database.ExecContext(ctx, `DELETE FROM ingestion_scopes WHERE scope_id = $1`, cascadeRepo); err != nil {
		t.Fatalf("delete cascade scope: %v", err)
	}
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM config_state_drift_repo_reopen_fingerprints WHERE scope_id = $1`, cascadeRepo).Scan(&count); err != nil || count != 0 {
		t.Fatalf("fingerprint count after scope CASCADE delete = (%d, %v), want (0, nil)", count, err)
	}

	// 2. Real Postgres delta-overlay JSONB + batched 5-backend O(1) scan + enqueue + reopen + trigger Ack.
	var stateScopes []string
	var workIDs []string
	var backendBlocks []string
	for i := 0; i < 5; i++ {
		key := fmt.Sprintf("live-%d.tfstate", i)
		sID, wID := seedLiveStateScope(t, ctx, database, "live-bucket", key, fmt.Sprintf("sg-%d", i))
		stateScopes = append(stateScopes, sID)
		workIDs = append(workIDs, wID)
		backendBlocks = append(backendBlocks, fmt.Sprintf(`{"backend_kind":"s3","bucket":"live-bucket","bucket_is_literal":true,"key":%q,"key_is_literal":true,"region":"us-east-1","region_is_literal":true}`, key))
	}
	_ = stateScopes

	const repoScope = "repo:github.com/example/live-multi"
	const repoID = "live-multi"
	seedLiveRepoScope(t, ctx, database, repoScope, repoID, "repo-full-1", "sha-full-1", "/repo-live", []driftOverlayFile{{
		factID: "f-live-main", stableKey: "file:live-multi:main.tf", relativePath: "main.tf",
		payload: fmt.Sprintf(`{"repo_id":%q,"relative_path":"main.tf","parsed_file_data":{"terraform_backends":[%s],"terraform_resources":[{"address":"aws_s3_bucket.app","resource_type":"aws_s3_bucket","resource_name":"app"}],"terraform_variables":[],"terraform_locals":[]}}`, repoID, strings.Join(backendBlocks, ",")),
	}})

	sqlDB := liveSQLDB{DB: database}
	inst, reader := newEnqueueInstruments(t)
	trigger := ConfigStateDriftRuntimeTrigger{
		Queue:       reducerqueue.NewReducerQueue(sqlDB, "", 0),
		DB:          sqlDB,
		Instruments: inst,
	}

	if err := trigger.TriggerConfigStateDriftForRepository(ctx, repoScope, "repo-full-1"); err != nil {
		t.Fatalf("Trigger(repo-full-1) error = %v", err)
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if got := canonicalReadSampleCount(rm); got != 1 {
		t.Fatalf("canonical read histogram samples = %d, want 1 across 5 active backends", got)
	}
	for _, wID := range workIDs {
		status, _, _ := readWorkItemStateLive(t, ctx, database, wID)
		if status != "pending" {
			t.Fatalf("work item %s status = %q, want pending", wID, status)
		}
	}

	// Delta generation changing only non-TF outputs.tf must hit unchanged fingerprint gate cleanly.
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, is_delta, source_commit_sha, delta_baseline_commit_sha, delta_union_base_commit_sha, observed_at, ingested_at, status, payload)
VALUES ('repo-delta-1', $1, 'sync', true, 'sha-delta-1', 'sha-full-1', 'sha-full-1', $2, $2, 'pending', '{}'::jsonb)`, repoScope, now); err != nil {
		t.Fatalf("seed delta generation: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ('f-delta-repo', $1, 'repo-delta-1', 'repository', fact_domain_family('repository'), 'repository:live-multi', 'git', 'repository:live-multi', $2, $2, '{"repo_id":"live-multi","local_path":"/repo-live","delta_generation":true,"delta_relative_paths":["outputs.tf"],"delta_deleted_relative_paths":[]}'::jsonb),
       ('f-delta-out', $1, 'repo-delta-1', 'file', fact_domain_family('file'), 'file:live-multi:outputs.tf', 'git', 'file:live-multi:outputs.tf', $2, $2, '{"repo_id":"live-multi","relative_path":"outputs.tf","parsed_file_data":{"terraform_resources":[],"terraform_modules":[]}}'::jsonb)`,
		repoScope, now); err != nil {
		t.Fatalf("seed delta facts: %v", err)
	}
	activateDriftOverlayGeneration(t, ctx, database, repoScope, "repo-full-1", "repo-delta-1")
	if err := trigger.TriggerConfigStateDriftForRepository(ctx, repoScope, "repo-delta-1"); err != nil {
		t.Fatalf("Trigger(repo-delta-1 unchanged) error = %v", err)
	}
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if got := canonicalReadSampleCount(rm); got != 1 {
		t.Fatalf("canonical read histogram samples after unchanged delta = %d, want 1", got)
	}
	if got := counterByOutcome(rm, "eshu_dp_config_state_drift_repo_reopen_outcomes_total", telemetry.ConfigStateDriftRepoReopenOutcomeUnchanged); got != 1 {
		t.Fatalf("unchanged outcome count = %d, want 1", got)
	}

	// 3. Test migration 365 enforce_cross_scope_required_replay trigger + ReopenSucceededBatch.
	workerQueue := reducerqueue.NewReducerQueue(sqlDB, "live-drift-worker", time.Minute)
	workerQueue.ClaimDomain = reducer.DomainConfigStateDrift
	claimedIntent, ok, err := workerQueue.Claim(ctx)
	if err != nil || !ok {
		t.Fatalf("Claim() = (%v, %v), want claimed", ok, err)
	}
	claimedWorkID := reducerqueue.ReducerWorkItemID(runtime.ReducerIntent{
		ScopeID: claimedIntent.ScopeID, GenerationID: claimedIntent.GenerationID, Domain: reducer.DomainConfigStateDrift,
	})
	// Mark another item succeeded directly to test ReopenSucceededBatch alongside claimed item.
	succeededWorkID := workIDs[0]
	if succeededWorkID == claimedWorkID {
		succeededWorkID = workIDs[1]
	}
	if _, err := database.ExecContext(ctx, `UPDATE fact_work_items SET status = 'succeeded', lease_owner = NULL, claim_until = NULL WHERE work_item_id = $1`, succeededWorkID); err != nil {
		t.Fatalf("mark succeeded item: %v", err)
	}

	seedLiveRepoScope(t, ctx, database, repoScope, repoID, "repo-full-2", "sha-full-2", "/repo-live", []driftOverlayFile{{
		factID: "f-live-main-2", stableKey: "file:live-multi:main.tf", relativePath: "main.tf",
		payload: fmt.Sprintf(`{"repo_id":%q,"relative_path":"main.tf","parsed_file_data":{"terraform_backends":[%s],"terraform_resources":[{"address":"aws_s3_bucket.app2","resource_type":"aws_s3_bucket","resource_name":"app2"}],"terraform_variables":[],"terraform_locals":[]}}`, repoID, strings.Join(backendBlocks, ",")),
	}})
	if _, err := database.ExecContext(ctx, `UPDATE scope_generations SET status = 'superseded' WHERE scope_id = $1 AND generation_id = 'repo-delta-1'`, repoScope); err != nil {
		t.Fatalf("supersede repo-delta-1: %v", err)
	}

	if err := trigger.TriggerConfigStateDriftForRepository(ctx, repoScope, "repo-full-2"); err != nil {
		t.Fatalf("Trigger(repo-full-2) error = %v", err)
	}
	status, _, reason := readWorkItemStateLive(t, ctx, database, succeededWorkID)
	if status != "pending" || !reason.Valid || reason.String != string(telemetry.RequeueReasonCrossScopeReplay) {
		t.Fatalf("succeeded item after reopen = (%q, %v), want (pending, cross_scope_replay)", status, reason)
	}
	_, flagged, reason := readWorkItemStateLive(t, ctx, database, claimedWorkID)
	if !flagged || !reason.Valid || reason.String != string(telemetry.RequeueReasonCrossScopeReplay) {
		t.Fatalf("claimed item after trigger = (flagged=%v, reason=%v), want (true, cross_scope_replay)", flagged, reason)
	}
	if err := workerQueue.Ack(ctx, claimedIntent, reducercontract.Result{}); err != nil {
		t.Fatalf("Ack(flagged claimed item) error = %v", err)
	}
	status, flagged, reason = readWorkItemStateLive(t, ctx, database, claimedWorkID)
	if status != "pending" || flagged || !reason.Valid || reason.String != string(telemetry.RequeueReasonCrossScopeReplay) {
		t.Fatalf("claimed item after Ack trigger = (%q, flagged=%v, reason=%v), want (pending, false, cross_scope_replay)", status, flagged, reason)
	}

	// 4. Capture EXPLAIN (ANALYZE, BUFFERS) plans on trigger hot queries.
	logLiveExplainPlan(t, ctx, database, "flag-inflight", flagConfigStateDriftInFlightReplayQuery, now, array.StringArray(workIDs))
	logLiveExplainPlan(t, ctx, database, "reopen-succeeded", reducerqueue.ReopenSucceededReducerWorkBatch(telemetry.RequeueReasonCrossScopeReplay), now, array.StringArray(workIDs))
	logLiveExplainPlan(t, ctx, database, "repo-config-active", tfstate.ActiveRepoTerraformConfigForOverlayQuery, repoScope)
	logLiveExplainPlan(t, ctx, database, "canonical-backend-active", tfstate.ActiveTerraformBackendCanonicalQuery)

	// 5. Measure production trigger p50/p95 and assert indexed plan shapes on a 250-repo live corpus.
	t.Run("scaled_perf_and_plan_assertions", func(t *testing.T) {
		runConfigStateDriftRepoReopenScaledPerfLive(t, ctx, database)
	})
}

func logLiveExplainPlan(t *testing.T, ctx context.Context, database *sql.DB, name, query string, args ...any) {
	t.Helper()
	rows, err := database.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN %s: %v", name, err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan EXPLAIN %s: %v", name, err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate EXPLAIN %s: %v", name, err)
	}
	if len(lines) == 0 {
		t.Fatalf("EXPLAIN %s returned empty plan", name)
	}
	t.Logf("EXPLAIN (ANALYZE, BUFFERS) [%s]:\n%s", name, strings.Join(lines, "\n"))
}

func TestConfigStateDriftRepoReopenTriggerDeletionsAndDeconflictionLive(t *testing.T) {
	ctx, database, _ := openRepoReopenLiveTestDB(t)
	sqlDB := liveSQLDB{DB: database}
	inst, reader := newEnqueueInstruments(t)
	trigger := ConfigStateDriftRuntimeTrigger{Queue: reducerqueue.NewReducerQueue(sqlDB, "", 0), DB: sqlDB, Instruments: inst}

	_, w1 := seedLiveStateScope(t, ctx, database, "f3-b1", "one.tfstate", "sg-f3-1")
	_, w2 := seedLiveStateScope(t, ctx, database, "f3-b2", "two.tfstate", "sg-f3-2")
	_, wShared := seedLiveStateScope(t, ctx, database, "f3-shared", "shared.tfstate", "sg-f3-shared")

	const repoA, repoB = "repo:github.com/example/f3-a", "repo:github.com/example/f3-b"
	seedLiveRepoScope(t, ctx, database, repoA, "f3-a", "a-1", "sha-a-1", "/a", []driftOverlayFile{
		{factID: "fa-1", stableKey: "file:f3-a:one.tf", relativePath: "one.tf", payload: `{"repo_id":"f3-a","relative_path":"one.tf","parsed_file_data":` + makeS3BackendFactJSON("f3-b1", "one.tfstate", true) + `}`},
		{factID: "fa-2", stableKey: "file:f3-a:two.tf", relativePath: "two.tf", payload: `{"repo_id":"f3-a","relative_path":"two.tf","parsed_file_data":` + makeS3BackendFactJSON("f3-b2", "two.tfstate", false) + `}`},
	})
	seedLiveRepoScope(t, ctx, database, repoB, "f3-b", "b-1", "sha-b-1", "/b", []driftOverlayFile{
		{factID: "fb-1", stableKey: "file:f3-b:shared.tf", relativePath: "shared.tf", payload: `{"repo_id":"f3-b","relative_path":"shared.tf","parsed_file_data":` + makeS3BackendFactJSON("f3-shared", "shared.tfstate", false) + `}`},
	})

	if err := trigger.TriggerConfigStateDriftForRepository(ctx, repoA, "a-1"); err != nil {
		t.Fatalf("Trigger(a-1) error = %v", err)
	}
	if _, err := database.ExecContext(ctx, `UPDATE fact_work_items SET status = 'succeeded' WHERE work_item_id = ANY($1::text[])`, array.StringArray([]string{w1, w2})); err != nil {
		t.Fatalf("mark w1/w2 succeeded: %v", err)
	}

	// Transition 1: remove two.tf backend while keeping one.tf -> both reopen.
	seedLiveRepoScope(t, ctx, database, repoA, "f3-a", "a-2", "sha-a-2", "/a", []driftOverlayFile{
		{factID: "fa-1b", stableKey: "file:f3-a:one.tf", relativePath: "one.tf", payload: `{"repo_id":"f3-a","relative_path":"one.tf","parsed_file_data":` + makeS3BackendFactJSON("f3-b1", "one.tfstate", true) + `}`},
	})
	if _, err := database.ExecContext(ctx, `UPDATE scope_generations SET status = 'superseded' WHERE scope_id = $1 AND generation_id = 'a-1'`, repoA); err != nil {
		t.Fatalf("supersede a-1: %v", err)
	}
	if err := trigger.TriggerConfigStateDriftForRepository(ctx, repoA, "a-2"); err != nil {
		t.Fatalf("Trigger(a-2) error = %v", err)
	}
	s1, _, _ := readWorkItemStateLive(t, ctx, database, w1)
	s2, _, _ := readWorkItemStateLive(t, ctx, database, w2)
	if s1 != "pending" || s2 != "pending" {
		t.Fatalf("single-backend removal statuses = (%q, %q), want (pending, pending)", s1, s2)
	}

	// Transition 2: remove last .tf file -> w1 reopens before fingerprint row is deleted.
	if _, err := database.ExecContext(ctx, `UPDATE fact_work_items SET status = 'succeeded' WHERE work_item_id = $1`, w1); err != nil {
		t.Fatalf("mark w1 succeeded: %v", err)
	}
	seedLiveRepoScope(t, ctx, database, repoA, "f3-a", "a-3", "sha-a-3", "/a", nil)
	if _, err := database.ExecContext(ctx, `UPDATE scope_generations SET status = 'superseded' WHERE scope_id = $1 AND generation_id = 'a-2'`, repoA); err != nil {
		t.Fatalf("supersede a-2: %v", err)
	}
	if err := trigger.TriggerConfigStateDriftForRepository(ctx, repoA, "a-3"); err != nil {
		t.Fatalf("Trigger(a-3 last .tf removed) error = %v", err)
	}
	s1, _, _ = readWorkItemStateLive(t, ctx, database, w1)
	if s1 != "pending" {
		t.Fatalf("w1 status after last .tf removed = %q, want pending", s1)
	}
	var fpCount int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM config_state_drift_repo_reopen_fingerprints WHERE scope_id = $1`, repoA).Scan(&fpCount); err != nil || fpCount != 0 {
		t.Fatalf("fingerprint row count after non_tf_cleared = (%d, %v), want 0", fpCount, err)
	}

	// Transition 3: conflict then clear -> repoB becomes unique owner when repoA drops shared.tf.
	if err := trigger.TriggerConfigStateDriftForRepository(ctx, repoB, "b-1"); err != nil {
		t.Fatalf("Trigger(b-1) error = %v", err)
	}
	if _, err := database.ExecContext(ctx, `UPDATE fact_work_items SET status = 'succeeded' WHERE work_item_id = $1`, wShared); err != nil {
		t.Fatalf("mark wShared succeeded: %v", err)
	}
	seedLiveRepoScope(t, ctx, database, repoA, "f3-a", "a-4", "sha-a-4", "/a", []driftOverlayFile{
		{factID: "fa-conflict", stableKey: "file:f3-a:shared.tf", relativePath: "shared.tf", payload: `{"repo_id":"f3-a","relative_path":"shared.tf","parsed_file_data":` + makeS3BackendFactJSON("f3-shared", "shared.tfstate", false) + `}`},
	})
	if _, err := database.ExecContext(ctx, `UPDATE scope_generations SET status = 'superseded' WHERE scope_id = $1 AND generation_id = 'a-3'`, repoA); err != nil {
		t.Fatalf("supersede a-3: %v", err)
	}
	if err := trigger.TriggerConfigStateDriftForRepository(ctx, repoA, "a-4"); err != nil {
		t.Fatalf("Trigger(a-4 conflict) error = %v", err)
	}
	if ss, _, _ := readWorkItemStateLive(t, ctx, database, wShared); ss != "succeeded" {
		t.Fatalf("wShared status under conflict = %q, want succeeded", ss)
	}
	seedLiveRepoScope(t, ctx, database, repoA, "f3-a", "a-5", "sha-a-5", "/a", nil)
	if _, err := database.ExecContext(ctx, `UPDATE scope_generations SET status = 'superseded' WHERE scope_id = $1 AND generation_id = 'a-4'`, repoA); err != nil {
		t.Fatalf("supersede a-4: %v", err)
	}
	if err := trigger.TriggerConfigStateDriftForRepository(ctx, repoA, "a-5"); err != nil {
		t.Fatalf("Trigger(a-5 conflict cleared) error = %v", err)
	}
	if ss, _, _ := readWorkItemStateLive(t, ctx, database, wShared); ss != "pending" {
		t.Fatalf("wShared status after conflict cleared = %q, want pending", ss)
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if got := counterByOutcome(rm, "eshu_dp_config_state_drift_repo_reopen_outcomes_total", telemetry.ConfigStateDriftRepoReopenOutcomeNonTFCleared); got != 2 {
		t.Fatalf("non_tf_cleared outcome = %d, want 2", got)
	}
}

func TestConfigStateDriftRepoReopenTriggerConcurrentAckContentionLive(t *testing.T) {
	ctx, database, targetDSN := openRepoReopenLiveTestDB(t)
	triggerConn := openReducerFairnessClaimerDB(t, ctx, targetDSN)
	workerConn := openReducerFairnessClaimerDB(t, ctx, targetDSN)

	_, workID := seedLiveStateScope(t, ctx, database, "race-bucket", "race.tfstate", "sg-race-1")
	const repoScope, repoID = "repo:github.com/example/race", "race-repo"
	seedLiveRepoScope(t, ctx, database, repoScope, repoID, "race-gen-0", "sha-race-0", "/race", []driftOverlayFile{{
		factID: "f-race-0", stableKey: "file:race-repo:main.tf", relativePath: "main.tf",
		payload: `{"repo_id":"race-repo","relative_path":"main.tf","parsed_file_data":` + makeS3BackendFactJSON("race-bucket", "race.tfstate", true) + `}`,
	}})

	trigger := ConfigStateDriftRuntimeTrigger{
		Queue: reducerqueue.NewReducerQueue(liveSQLDB{DB: triggerConn}, "", 0),
		DB:    liveSQLDB{DB: triggerConn},
	}
	workerQueue := reducerqueue.NewReducerQueue(liveSQLDB{DB: workerConn}, "race-worker", time.Minute)
	workerQueue.ClaimDomain = reducer.DomainConfigStateDrift

	if err := trigger.TriggerConfigStateDriftForRepository(ctx, repoScope, "race-gen-0"); err != nil {
		t.Fatalf("warmup Trigger error = %v", err)
	}

	const rounds = 12
	for round := 1; round <= rounds; round++ {
		intent, claimed, err := workerQueue.Claim(ctx)
		if err != nil || !claimed {
			t.Fatalf("round %d Claim() = (%v, %v), want true/nil", round, claimed, err)
		}

		prevGen := fmt.Sprintf("race-gen-%d", round-1)
		nextGen := fmt.Sprintf("race-gen-%d", round)
		seedLiveRepoScope(t, ctx, database, repoScope, repoID, nextGen, fmt.Sprintf("sha-race-%d", round), "/race", []driftOverlayFile{{
			factID: fmt.Sprintf("f-race-%d", round), stableKey: "file:race-repo:main.tf", relativePath: "main.tf",
			payload: fmt.Sprintf(`{"repo_id":"race-repo","relative_path":"main.tf","parsed_file_data":{"terraform_backends":[%s],"terraform_resources":[{"address":"aws_s3_bucket.r_%d","resource_type":"aws_s3_bucket","resource_name":"r_%d"}],"terraform_variables":[],"terraform_locals":[]}}`,
				`{"backend_kind":"s3","bucket":"race-bucket","bucket_is_literal":true,"key":"race.tfstate","key_is_literal":true,"region":"us-east-1","region_is_literal":true}`,
				round, round),
		}})
		if _, err := database.ExecContext(ctx, `UPDATE scope_generations SET status = 'superseded' WHERE scope_id = $1 AND generation_id = $2`, repoScope, prevGen); err != nil {
			t.Fatalf("round %d supersede %s: %v", round, prevGen, err)
		}

		var ready sync.WaitGroup
		ready.Add(2)
		start := make(chan struct{})
		errs := make(chan error, 2)

		go func() {
			ready.Done()
			<-start
			errs <- workerQueue.Ack(ctx, intent, reducercontract.Result{})
		}()
		go func() {
			ready.Done()
			<-start
			errs <- trigger.TriggerConfigStateDriftForRepository(ctx, repoScope, nextGen)
		}()

		ready.Wait()
		close(start)
		for i := 0; i < 2; i++ {
			if err := <-errs; err != nil {
				t.Fatalf("round %d concurrent error = %v", round, err)
			}
		}

		status, flagged, reason := readWorkItemStateLive(t, ctx, database, workID)
		if status != "pending" || flagged || !reason.Valid || reason.String != string(telemetry.RequeueReasonCrossScopeReplay) {
			t.Fatalf("round %d stranded/wrong post-race state: status=%q flagged=%v reason=%v", round, status, flagged, reason)
		}
	}
}
