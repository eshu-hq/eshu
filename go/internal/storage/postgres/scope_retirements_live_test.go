// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12770 disposable PostgreSQL 18 proof for standalone non-repository collector scope retirement: validates orphan preconditions, fence locking, idempotency, lease claim, full purge across cascade/explicit/sidecar tables with sibling scope isolation, EXPLAIN (ANALYZE, BUFFERS), and information_schema census completeness
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestScopeRetirementsEndToEndLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "scope_retire",
		"set ESHU_POSTGRES_DSN to run standalone scope retirement live tests")

	store := NewScopeRetirementStore(SQLDB{DB: database}, SQLDB{DB: database})
	now := time.Now().UTC()

	scopeA := "oci-registry://ghcr.io/acme/retired-orphan"
	genA := "gen-oci-a-1"
	scopeB := "oci-registry://ghcr.io/acme/active-sibling"
	genB := "gen-oci-b-1"
	repoScope := "git-repository-scope:repository:r_12770"
	parentScope := "aws://123456789012"
	childScope := "aws://123456789012/us-east-1"

	seedScope := func(scopeID, scopeKind, collectorKind string, parent any, genID, genStatus string) {
		t.Helper()
		var activeGen any
		if genStatus == "active" {
			activeGen = genID
		}
		execLive(t, ctx, database, `INSERT INTO ingestion_scopes
			(scope_id, scope_kind, source_system, source_key, parent_scope_id, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
			VALUES ($1, $2, $3, $1, $4, $3, $1, $5, $5, 'active', $6, '{}'::jsonb)`,
			scopeID, scopeKind, collectorKind, parent, now, activeGen)
		if genID != "" {
			execLive(t, ctx, database, `INSERT INTO scope_generations
				(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
				VALUES ($1, $2, 'snapshot', $3, $3, $4, '{}'::jsonb)`,
				genID, scopeID, now, genStatus)
		}
	}

	seedScope(scopeA, "container_registry_repository", "oci_registry", nil, genA, "active")
	seedScope(scopeB, "container_registry_repository", "oci_registry", nil, genB, "active")
	seedScope(repoScope, "repository", "git", nil, "gen-repo-1", "active")
	seedScope(parentScope, "account", "aws", nil, "gen-parent-1", "active")
	seedScope(childScope, "region", "aws", parentScope, "gen-child-1", "active")

	// Seed rows for BOTH scopeA and scopeB across cascade, explicit-delete,
	// sidecar, and kind-level kept tables.
	execLive(t, ctx, database, `INSERT INTO workflow_runs (run_id, trigger_kind, status, created_at, updated_at)
		VALUES ('run-12770', 'schedule', 'succeeded', $1, $1)`, now)
	for _, s := range []struct {
		id, gen, suffix string
	}{{scopeA, genA, "a"}, {scopeB, genB, "b"}} {
		execLive(t, ctx, database, `INSERT INTO fact_records
			(fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, collector_kind, source_system, source_fact_key, domain_family, observed_at, ingested_at, is_tombstone, payload)
			VALUES ($1, $2, $3, 'sbom.component', $4, '1.0.0', 'oci_registry', 'oci_registry', $4, 'supply_chain', $5, $5, false, '{}'::jsonb)`,
			"fact-"+s.suffix, s.id, s.gen, "k-"+s.suffix, now)
		execLive(t, ctx, database, `INSERT INTO sbom_components_current
			(scope_id, document_id, component_key, generation_id, package_name, version, purl, observed_at, updated_at)
			VALUES ($1, $2, $3, $4, 'pkg', '1.0.0', 'pkg:npm/pkg@1.0.0', $5, $5)`,
			s.id, "doc-"+s.suffix, "comp-"+s.suffix, s.gen, now)
		execLive(t, ctx, database, `INSERT INTO shared_projection_intents
			(intent_id, projection_domain, partition_key, scope_id, acceptance_unit_id, repository_id, source_run_id, generation_id, payload, created_at)
			VALUES ($1, 'oci', 'p0', $2, $2, '', 'run-12770', $3, '{}'::jsonb, $4)`,
			"intent-"+s.suffix, s.id, s.gen, now)
		execLive(t, ctx, database, `INSERT INTO collector_generation_dead_letters
			(generation_id, scope_id, collector_kind, source_system, scope_kind, partition_key, trigger_kind, failure_class, failure_message, status, first_dead_lettered_at, last_dead_lettered_at, updated_at)
			VALUES ($1, $2, 'oci_registry', 'oci_registry', 'container_registry_repository', $2, 'snapshot', 'transient', 'boom', 'dead_lettered', $3, $3, $3)`,
			s.gen, s.id, now)
		execLive(t, ctx, database, `INSERT INTO workflow_work_items
			(work_item_id, run_id, collector_kind, collector_instance_id, source_system, scope_id, acceptance_unit_id, source_run_id, generation_id, status, created_at, updated_at)
			VALUES ($1, 'run-12770', 'oci_registry', 'inst-1', 'oci_registry', $2, $2, 'run-12770', $3, 'succeeded', $4, $4)`,
			"wwi-"+s.suffix, s.id, s.gen, now)
		execLive(t, ctx, database, `INSERT INTO collector_terminal_failure_acknowledgements
			(collector_kind, collector_instance_id, scope_id, failure_class, failure_at, work_item_id, reason, actor_class, actor_id_hash, acknowledged_at)
			VALUES ('oci_registry', 'inst-1', $1, 'auth', $2, $3, 'known orphan', 'operator', 'ah', $2)`,
			s.id, now, "wwi-"+s.suffix)
		execLive(t, ctx, database, `INSERT INTO supply_chain_impact_scope_pass_state
			(scope_id, fencing_token, partial_evidence, last_pass_at, updated_at)
			VALUES ($1, 1, false, $2, $2)`,
			s.id, now)
		execLive(t, ctx, database, `INSERT INTO package_registry_identity_keys
			(fact_id, scope_id, generation_id, ecosystem, package_name, package_id)
			VALUES ($1, $2, $3, 'npm', 'pkg', 'pkg:npm/pkg@1.0.0')`,
			"fact-"+s.suffix, s.id, s.gen)
		execLive(t, ctx, database, `INSERT INTO reducer_readiness_waits
			(scope_id, domain, first_deferred_at, missing_fingerprint, anchor_epoch, updated_at)
			VALUES ($1, 'supply_chain', $2, 'fp', 1, $2)`,
			s.id, now)
	}
	// Kind-level kept table must survive untouched.
	execLive(t, ctx, database, `INSERT INTO aws_scan_status
		(collector_instance_id, account_id, region, service_kind, scope_id, status, commit_status, updated_at)
		VALUES ('inst-aws', '123456789012', 'us-east-1', 'ec2', $1, 'succeeded', 'committed', $2)`, scopeA, now)

	// 1. Negative precondition proofs.
	if _, err := store.PreviewScopes(ctx, []string{"oci-registry://does-not-exist"}); !errors.Is(err, ErrScopeRetirementNotFound) {
		t.Fatalf("unknown scope err = %v, want ErrScopeRetirementNotFound", err)
	}
	if _, err := store.PreviewScopes(ctx, []string{repoScope}); !errors.Is(err, ErrScopeRetirementRepositoryScope) {
		t.Fatalf("repo scope err = %v, want ErrScopeRetirementRepositoryScope", err)
	}
	if _, err := store.PreviewScopes(ctx, []string{parentScope}); !errors.Is(err, ErrScopeRetirementHasChildren) {
		t.Fatalf("parent scope err = %v, want ErrScopeRetirementHasChildren", err)
	}

	// Plant a live workflow_work_item on scopeA -> must refuse with ErrScopeRetirementLiveWork.
	execLive(t, ctx, database, `INSERT INTO workflow_work_items
		(work_item_id, run_id, collector_kind, collector_instance_id, source_system, scope_id, acceptance_unit_id, source_run_id, generation_id, status, created_at, updated_at)
		VALUES ('wwi-live', 'run-12770', 'oci_registry', 'inst-1', 'oci_registry', $1, $1, 'run-12770', $2, 'pending', $3, $3)`,
		scopeA, genA, now)
	if _, err := store.PreviewScopes(ctx, []string{scopeA}); !errors.Is(err, ErrScopeRetirementLiveWork) {
		t.Fatalf("live workflow_work_item err = %v, want ErrScopeRetirementLiveWork", err)
	}
	execLive(t, ctx, database, `DELETE FROM workflow_work_items WHERE work_item_id = 'wwi-live'`)

	// Plant a pending generation on scopeA -> must refuse with ErrScopeRetirementLiveWork.
	execLive(t, ctx, database, `INSERT INTO scope_generations
		(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
		VALUES ('gen-pending-a', $1, 'snapshot', $2, $2, 'pending', '{}'::jsonb)`,
		scopeA, now)
	if _, err := store.PreviewScopes(ctx, []string{scopeA}); !errors.Is(err, ErrScopeRetirementLiveWork) {
		t.Fatalf("pending generation err = %v, want ErrScopeRetirementLiveWork", err)
	}
	execLive(t, ctx, database, `DELETE FROM scope_generations WHERE generation_id = 'gen-pending-a'`)

	// 2. Dry-run preview: returns exact counts, opens NO tombstone.
	previews, err := store.PreviewScopes(ctx, []string{scopeA})
	if err != nil {
		t.Fatalf("PreviewScopes(scopeA): %v", err)
	}
	if len(previews) != 1 || previews[0].Generations != 1 || previews[0].FactRecords != 1 || previews[0].SharedIntents != 1 {
		t.Fatalf("unexpected preview: %+v", previews)
	}
	if got := countLive(t, ctx, database, `SELECT count(*) FROM scope_retirements`); got != 0 {
		t.Fatalf("dry-run opened %d tombstones, want 0", got)
	}

	// Capture EXPLAIN (ANALYZE, BUFFERS) for fence/orphan predicates.
	for _, q := range []struct {
		name, sql string
	}{
		{"scope_lookup", `EXPLAIN (ANALYZE, BUFFERS) SELECT scope_id, scope_kind, collector_kind FROM ingestion_scopes WHERE scope_id = $1`},
		{"child_check", `EXPLAIN (ANALYZE, BUFFERS) SELECT EXISTS(SELECT 1 FROM ingestion_scopes WHERE parent_scope_id = $1)`},
		{"fact_work_check", `EXPLAIN (ANALYZE, BUFFERS) SELECT EXISTS(SELECT 1 FROM fact_work_items WHERE scope_id = $1 AND status IN ('pending','claimed','running'))`},
		{"workflow_work_check", `EXPLAIN (ANALYZE, BUFFERS) SELECT EXISTS(SELECT 1 FROM workflow_work_items WHERE scope_id = $1 AND status IN ('pending','claimed','running'))`},
		{"pending_gen_check", `EXPLAIN (ANALYZE, BUFFERS) SELECT EXISTS(SELECT 1 FROM scope_generations WHERE scope_id = $1 AND status = 'pending')`},
	} {
		plan := explainLive(t, ctx, database, q.sql, scopeA)
		t.Logf("EXPLAIN %s:\n%s", q.name, plan)
	}

	// 3. FenceScopes on scopeA.
	fenceReq := ScopeRetirementFenceRequest{
		Items: []ScopeRetirementMarkItem{
			{RetirementID: "sr_12770_a", ScopeID: scopeA, ScopeIDHash: sha256HexString(scopeA)},
		},
		ReasonCode:         RetirementReasonOperatorRetired,
		ReasonHash:         sha256HexString("orphaned oci scope"),
		ActorClass:         "operator",
		ActorIDHash:        sha256HexString("op-1"),
		IdempotencyKeyHash: sha256HexString("idem-1"),
	}
	fenced, err := store.FenceScopes(ctx, fenceReq)
	if err != nil {
		t.Fatalf("FenceScopes: %v", err)
	}
	if fenced.Duplicate || len(fenced.Retirements) != 1 || fenced.Retirements[0].Phase != ScopeRetirementPhaseFenced {
		t.Fatalf("unexpected fence result: %+v", fenced)
	}
	if len(fenced.Retirements[0].CapturedGenerationIDs) != 1 || fenced.Retirements[0].CapturedGenerationIDs[0] != genA {
		t.Fatalf("captured_generation_ids = %v, want [%s]", fenced.Retirements[0].CapturedGenerationIDs, genA)
	}
	// Verify active generation was superseded and active_generation_id nulled.
	var genStatus string
	if err := database.QueryRowContext(ctx, `SELECT status FROM scope_generations WHERE generation_id = $1`, genA).Scan(&genStatus); err != nil {
		t.Fatalf("read gen status: %v", err)
	}
	if genStatus != "superseded" {
		t.Fatalf("scopeA generation status = %q, want superseded", genStatus)
	}
	var activeGen sql.NullString
	if err := database.QueryRowContext(ctx, `SELECT active_generation_id FROM ingestion_scopes WHERE scope_id = $1`, scopeA).Scan(&activeGen); err != nil {
		t.Fatalf("read active_generation_id: %v", err)
	}
	if activeGen.Valid {
		t.Fatalf("scopeA active_generation_id = %q, want NULL", activeGen.String)
	}

	// Same-key re-POST resumes with Duplicate=true.
	dupReq := fenceReq
	dupReq.Items = []ScopeRetirementMarkItem{{RetirementID: "sr_12770_dup", ScopeID: scopeA, ScopeIDHash: sha256HexString(scopeA)}}
	resumed, err := store.FenceScopes(ctx, dupReq)
	if err != nil {
		t.Fatalf("same-key FenceScopes: %v", err)
	}
	if !resumed.Duplicate || resumed.Retirements[0].RetirementID != "sr_12770_a" {
		t.Fatalf("same-key resume = %+v, want Duplicate=true id=sr_12770_a", resumed)
	}

	// Different-key re-POST refuses with ErrScopeRetirementAlreadyOpen.
	diffReq := fenceReq
	diffReq.IdempotencyKeyHash = sha256HexString("idem-other")
	if _, err := store.FenceScopes(ctx, diffReq); !errors.Is(err, ErrScopeRetirementAlreadyOpen) {
		t.Fatalf("different-key FenceScopes err = %v, want ErrScopeRetirementAlreadyOpen", err)
	}

	// 4. ClaimNextPending + lease exclusivity + graph progress + Postgres purge.
	claimed, err := store.ClaimNextPending(ctx, "reducer-worker-1", 5*time.Minute)
	if err != nil || claimed == nil || claimed.RetirementID != "sr_12770_a" {
		t.Fatalf("ClaimNextPending = (%+v, %v), want sr_12770_a", claimed, err)
	}
	secondClaim, err := store.ClaimNextPending(ctx, "reducer-worker-2", 5*time.Minute)
	if err != nil || secondClaim != nil {
		t.Fatalf("second ClaimNextPending while leased = (%+v, %v), want nil", secondClaim, err)
	}
	if err := store.RecordGraphRetracted(ctx, "sr_12770_a", "reducer-worker-1", 3, 5, "done"); err != nil {
		t.Fatalf("RecordGraphRetracted: %v", err)
	}
	completed, err := store.PurgeStandaloneScope(ctx, "sr_12770_a", "reducer-worker-1")
	if err != nil {
		t.Fatalf("PurgeStandaloneScope: %v", err)
	}
	if completed.State != ScopeRetirementStateComplete || completed.Phase != ScopeRetirementPhaseComplete || completed.RetiredAt == nil {
		t.Fatalf("completed record = %+v, want complete/complete with retired_at", completed)
	}
	if completed.RowsDeleted["ingestion_scopes"] != 1 || completed.RowsDeleted["shared_projection_intents"] != 1 || completed.RowsDeleted["workflow_work_items"] != 1 {
		t.Fatalf("unexpected rows_deleted ledger: %+v", completed.RowsDeleted)
	}

	// 5. Verify zero residue for scopeA and untouched sibling scopeB!
	for _, check := range []struct {
		table, col string
	}{
		{"ingestion_scopes", "scope_id"},
		{"scope_generations", "scope_id"},
		{"fact_records", "scope_id"},
		{"sbom_components_current", "scope_id"},
		{"shared_projection_intents", "scope_id"},
		{"collector_generation_dead_letters", "scope_id"},
		{"workflow_work_items", "scope_id"},
		{"collector_terminal_failure_acknowledgements", "scope_id"},
		{"supply_chain_impact_scope_pass_state", "scope_id"},
		{"package_registry_identity_keys", "scope_id"},
		{"reducer_readiness_waits", "scope_id"},
	} {
		q := "SELECT count(*) FROM " + check.table + " WHERE " + check.col + " = $1"
		if gotA := countLive(t, ctx, database, q, scopeA); gotA != 0 {
			t.Errorf("residue for retired scopeA in %s: %d rows", check.table, gotA)
		}
		if gotB := countLive(t, ctx, database, q, scopeB); gotB != 1 {
			t.Errorf("sibling scopeB damaged in %s: got %d rows, want 1", check.table, gotB)
		}
	}
	// Kind-level kept table untouched.
	if got := countLive(t, ctx, database, `SELECT count(*) FROM aws_scan_status WHERE scope_id = $1`, scopeA); got != 1 {
		t.Errorf("aws_scan_status rows = %d, want 1 (kept untouched)", got)
	}
	// Idempotent re-purge returns completed record without error.
	again, err := store.PurgeStandaloneScope(ctx, "sr_12770_a", "reducer-worker-1")
	if err != nil || again.State != ScopeRetirementStateComplete {
		t.Fatalf("re-purge = (%+v, %v), want idempotent complete", again, err)
	}
}

func TestStandaloneScopeCensusClassifiesEveryTableLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "standalone_census",
		"set ESHU_POSTGRES_DSN to run standalone scope retirement census proof")

	unclassified, stale, err := StandaloneScopeCensusUnclassified(ctx, database)
	if err != nil {
		t.Fatalf("StandaloneScopeCensusUnclassified: %v", err)
	}
	if len(unclassified) != 0 || len(stale) != 0 {
		t.Fatalf("standalone census mismatch: unclassified=%+v stale=%v", unclassified, stale)
	}

	// Seeded violation RED/GREEN sensitivity proof.
	execLive(t, ctx, database, `CREATE TABLE standalone_census_probe (id BIGSERIAL PRIMARY KEY, scope_id TEXT NOT NULL)`)
	unclassified, _, err = StandaloneScopeCensusUnclassified(ctx, database)
	if err != nil {
		t.Fatalf("StandaloneScopeCensusUnclassified with probe: %v", err)
	}
	found := false
	for _, hit := range unclassified {
		if hit.Table == "standalone_census_probe" {
			found = true
		}
	}
	if !found {
		t.Fatalf("seeded violation table not reported unclassified: %+v", unclassified)
	}
	execLive(t, ctx, database, `DROP TABLE standalone_census_probe`)
	unclassified, stale, err = StandaloneScopeCensusUnclassified(ctx, database)
	if err != nil || len(unclassified) != 0 || len(stale) != 0 {
		t.Fatalf("after drop: err=%v unclassified=%+v stale=%v", err, unclassified, stale)
	}
}

func execLive(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

func countLive(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := db.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", query, err)
	}
	return n
}

func explainLive(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("explain %q: %v", query, err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan explain: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("explain rows: %v", err)
	}
	return strings.Join(lines, "\n")
}
