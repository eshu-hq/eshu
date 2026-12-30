// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12770 disposable PostgreSQL 18 proof for standalone non-repository collector scope retirement: validates collector_kind allowlist and orphan preconditions, fence locking, idempotency, concurrent SKIP LOCKED claim and stale-lease fencing, post-fence live-work re-validation, cumulative graph count retry accounting, full purge across cascade/explicit/sidecar tables (including vulnerability_source_state_packages) with field-level sibling scope isolation, EXPLAIN (ANALYZE, BUFFERS), and information_schema census completeness
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/retirement"
	retirementstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement/store"
)

func seedStandaloneScopeLive(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	scopeID, scopeKind, collectorKind string,
	parent any,
	genID, genStatus string,
	now time.Time,
) {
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

func TestScopeRetirementsEndToEndLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "scope_retire",
		"set ESHU_POSTGRES_DSN to run standalone scope retirement live tests")

	store := NewScopeRetirementStore(SQLDB{DB: database}, SQLDB{DB: database})
	now := time.Now().UTC().Truncate(time.Microsecond)

	scopeA := "oci-registry://ghcr.io/acme/retired-orphan"
	genA := "gen-oci-a-1"
	scopeB := "oci-registry://ghcr.io/acme/active-sibling"
	genB := "gen-oci-b-1"
	repoScope := "git-repository-scope:repository:r_12770"
	parentScope := "oci-registry://ghcr.io/acme/parent"
	childScope := "oci-registry://ghcr.io/acme/parent/child"
	tfStateScope := "state_snapshot:s3://acme-tf/prod.tfstate"
	awsScope := "aws://123456789012/us-east-1"

	seedStandaloneScopeLive(t, ctx, database, scopeA, "container_registry_repository", "oci_registry", nil, genA, "active", now)
	seedStandaloneScopeLive(t, ctx, database, scopeB, "container_registry_repository", "oci_registry", nil, genB, "active", now)
	seedStandaloneScopeLive(t, ctx, database, repoScope, "repository", "git", nil, "gen-repo-1", "active", now)
	seedStandaloneScopeLive(t, ctx, database, parentScope, "container_registry_repository", "oci_registry", nil, "gen-parent-1", "active", now)
	seedStandaloneScopeLive(t, ctx, database, childScope, "container_registry_repository", "oci_registry", parentScope, "gen-child-1", "active", now)
	seedStandaloneScopeLive(t, ctx, database, tfStateScope, "terraform_state", "terraform_state", nil, "gen-tf-1", "active", now)
	seedStandaloneScopeLive(t, ctx, database, awsScope, "region", "aws", nil, "gen-aws-1", "active", now)

	// Populate background rows so EXPLAIN (ANALYZE, BUFFERS) runs against a
	// non-trivial fixture and exercises indexes.
	execLive(t, ctx, database, `INSERT INTO workflow_runs (run_id, trigger_kind, status, created_at, updated_at)
		VALUES ('run-12770', 'schedule', 'succeeded', $1, $1)`, now)
	for i := 0; i < 200; i++ {
		bgScope := fmt.Sprintf("oci-registry://ghcr.io/acme/bg-%03d", i)
		bgGen := fmt.Sprintf("gen-bg-%03d", i)
		seedStandaloneScopeLive(t, ctx, database, bgScope, "container_registry_repository", "oci_registry", nil, bgGen, "active", now)
		execLive(t, ctx, database, `INSERT INTO workflow_work_items
			(work_item_id, run_id, collector_kind, collector_instance_id, source_system, scope_id, acceptance_unit_id, source_run_id, generation_id, status, created_at, updated_at)
			VALUES ($1, 'run-12770', 'oci_registry', 'inst-1', 'oci_registry', $2, $2, 'run-12770', $3, 'succeeded', $4, $4)`,
			fmt.Sprintf("wwi-bg-%03d", i), bgScope, bgGen, now)
	}

	// Seed rows for BOTH scopeA and scopeB across cascade, explicit-delete,
	// sidecar, vulnerability_source_state_packages, and kept tables.
	for _, s := range []struct {
		id, gen, suffix string
	}{{scopeA, genA, "a"}, {scopeB, genB, "b"}} {
		execLive(t, ctx, database, `INSERT INTO fact_records
			(fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, collector_kind, source_system, source_fact_key, domain_family, observed_at, ingested_at, is_tombstone, payload)
			VALUES ($1, $2, $3, 'sbom.component', $4, '1.0.0', 'oci_registry', 'oci_registry', $4, 'supply_chain', $5, $5, false, '{"marker":"keep"}'::jsonb)`,
			"fact-"+s.suffix, s.id, s.gen, "k-"+s.suffix, now)
		execLive(t, ctx, database, `INSERT INTO sbom_components_current
			(scope_id, document_id, component_key, generation_id, package_name, version, purl, observed_at, updated_at)
			VALUES ($1, $2, $3, $4, 'pkg-' || $5, '1.0.0', 'pkg:npm/pkg@1.0.0', $6, $6)`,
			s.id, "doc-"+s.suffix, "comp-"+s.suffix, s.gen, s.suffix, now)
		execLive(t, ctx, database, `INSERT INTO shared_projection_intents
			(intent_id, projection_domain, partition_key, scope_id, acceptance_unit_id, repository_id, source_run_id, generation_id, payload, created_at)
			VALUES ($1, 'oci', 'p0', $2, $2, '', 'run-12770', $3, '{"k":"v"}'::jsonb, $4)`,
			"intent-"+s.suffix, s.id, s.gen, now)
		execLive(t, ctx, database, `INSERT INTO collector_generation_dead_letters
			(generation_id, scope_id, collector_kind, source_system, scope_kind, partition_key, trigger_kind, failure_class, failure_message, status, first_dead_lettered_at, last_dead_lettered_at, updated_at)
			VALUES ($1, $2, 'oci_registry', 'oci_registry', 'container_registry_repository', $2, 'snapshot', 'transient', 'boom-' || $3, 'dead_lettered', $4, $4, $4)`,
			s.gen, s.id, s.suffix, now)
		execLive(t, ctx, database, `INSERT INTO workflow_work_items
			(work_item_id, run_id, collector_kind, collector_instance_id, source_system, scope_id, acceptance_unit_id, source_run_id, generation_id, status, created_at, updated_at)
			VALUES ($1, 'run-12770', 'oci_registry', 'inst-1', 'oci_registry', $2, $2, 'run-12770', $3, 'succeeded', $4, $4)`,
			"wwi-"+s.suffix, s.id, s.gen, now)
		execLive(t, ctx, database, `INSERT INTO collector_terminal_failure_acknowledgements
			(collector_kind, collector_instance_id, scope_id, failure_class, failure_at, work_item_id, reason, actor_class, actor_id_hash, acknowledged_at)
			VALUES ('oci_registry', 'inst-1', $1, 'auth', $2, $3, 'known orphan-' || $4, 'operator', 'ah', $2)`,
			s.id, now, "wwi-"+s.suffix, s.suffix)
		execLive(t, ctx, database, `INSERT INTO supply_chain_impact_scope_pass_state
			(scope_id, fencing_token, partial_evidence, last_pass_at, updated_at)
			VALUES ($1, 1, false, $2, $2)`,
			s.id, now)
		execLive(t, ctx, database, `INSERT INTO package_registry_identity_keys
			(fact_id, scope_id, generation_id, ecosystem, package_name, package_id)
			VALUES ($1, $2, $3, 'npm', 'pkg-' || $4, 'pkg:npm/pkg@1.0.0')`,
			"fact-"+s.suffix, s.id, s.gen, s.suffix)
		execLive(t, ctx, database, `INSERT INTO reducer_readiness_waits
			(scope_id, domain, first_deferred_at, missing_fingerprint, anchor_epoch, updated_at)
			VALUES ($1, 'supply_chain', $2, 'fp-' || $3, 1, $2)`,
			s.id, now, s.suffix)
		execLive(t, ctx, database, `INSERT INTO vulnerability_source_state_packages
			(collector_instance_id, scope_id, ecosystem, package_name)
			VALUES ('vuln-inst-1', $1, 'npm', 'pkg-' || $2)`,
			s.id, s.suffix)
	}
	// Kind-level kept table must survive untouched.
	execLive(t, ctx, database, `INSERT INTO aws_scan_status
		(collector_instance_id, account_id, region, service_kind, scope_id, status, commit_status, updated_at)
		VALUES ('inst-aws', '123456789012', 'us-east-1', 'ec2', $1, 'succeeded', 'committed', $2)`, scopeA, now)
	execLive(t, ctx, database, `ANALYZE`)

	// 1. Negative precondition proofs (including F2 unsupported_collector_kind).
	if _, err := store.PreviewScopes(ctx, []string{"oci-registry://does-not-exist"}); !errors.Is(err, ErrScopeRetirementNotFound) {
		t.Fatalf("unknown scope err = %v, want ErrScopeRetirementNotFound", err)
	}
	if _, err := store.PreviewScopes(ctx, []string{repoScope}); !errors.Is(err, ErrScopeRetirementRepositoryScope) {
		t.Fatalf("repo scope err = %v, want ErrScopeRetirementRepositoryScope", err)
	}
	for _, tc := range []struct {
		scopeID string
		kind    string
	}{
		{tfStateScope, "terraform_state"},
		{awsScope, "aws"},
	} {
		_, err := store.PreviewScopes(ctx, []string{tc.scopeID})
		if !errors.Is(err, ErrScopeRetirementUnsupportedCollectorKind) {
			t.Fatalf("PreviewScopes(%s) err = %v, want ErrScopeRetirementUnsupportedCollectorKind", tc.scopeID, err)
		}
		if !strings.Contains(err.Error(), tc.scopeID) || !strings.Contains(err.Error(), tc.kind) {
			t.Fatalf("PreviewScopes(%s) err = %q, want scope_id and collector_kind", tc.scopeID, err.Error())
		}
		_, fenceErr := store.FenceScopes(ctx, ScopeRetirementFenceRequest{
			Items:              []ScopeRetirementMarkItem{{RetirementID: "sr_refused_" + tc.kind, ScopeID: tc.scopeID, ScopeIDHash: sha256HexString(tc.scopeID)}},
			ReasonCode:         retirementstore.RetirementReasonOperatorRetired,
			ReasonHash:         sha256HexString("unsupported test"),
			ActorClass:         "operator",
			ActorIDHash:        sha256HexString("op-1"),
			IdempotencyKeyHash: sha256HexString("idem-" + tc.kind),
		})
		if !errors.Is(fenceErr, ErrScopeRetirementUnsupportedCollectorKind) {
			t.Fatalf("FenceScopes(%s) err = %v, want ErrScopeRetirementUnsupportedCollectorKind", tc.scopeID, fenceErr)
		}
		if got := countLive(t, ctx, database, `SELECT count(*) FROM scope_retirements WHERE scope_id = $1`, tc.scopeID); got != 0 {
			t.Fatalf("refused FenceScopes(%s) wrote %d tombstones, want 0", tc.scopeID, got)
		}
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

	// Capture EXPLAIN (ANALYZE, BUFFERS) (default + enable_seqscan=off) and
	// backing pg_indexes proof for fence/orphan/claim predicates.
	t.Logf("pg_indexes for scope_retirements/ingestion_scopes/scope_generations/fact_work_items/workflow_work_items:\n%s",
		queryIndexDefsLive(t, ctx, database))
	for _, q := range []struct {
		name, sql string
		args      []any
	}{
		{"scope_lookup", `EXPLAIN (ANALYZE, BUFFERS) SELECT scope_id, scope_kind, collector_kind FROM ingestion_scopes WHERE scope_id = $1`, []any{scopeA}},
		{"child_check", `EXPLAIN (ANALYZE, BUFFERS) SELECT EXISTS(SELECT 1 FROM ingestion_scopes WHERE parent_scope_id = $1)`, []any{scopeA}},
		{"fact_work_check", `EXPLAIN (ANALYZE, BUFFERS) SELECT EXISTS(SELECT 1 FROM fact_work_items WHERE scope_id = $1 AND status IN ` + scopeRetirementLiveWorkStatusesSQL + `)`, []any{scopeA}},
		{"workflow_work_check", `EXPLAIN (ANALYZE, BUFFERS) SELECT EXISTS(SELECT 1 FROM workflow_work_items WHERE scope_id = $1 AND status IN ` + scopeRetirementLiveWorkStatusesSQL + `)`, []any{scopeA}},
		{"pending_gen_check", `EXPLAIN (ANALYZE, BUFFERS) SELECT EXISTS(SELECT 1 FROM scope_generations WHERE scope_id = $1 AND status IN ('pending','active'))`, []any{scopeA}},
	} {
		defaultPlan := explainLive(t, ctx, database, q.sql, q.args...)
		noSeqPlan := explainNoSeqScanLive(t, ctx, database, q.sql, q.args...)
		t.Logf("EXPLAIN default %s:\n%s\nEXPLAIN enable_seqscan=off %s:\n%s", q.name, defaultPlan, q.name, noSeqPlan)
	}

	// 3. FenceScopes on scopeA.
	fenceReq := ScopeRetirementFenceRequest{
		Items: []ScopeRetirementMarkItem{
			{RetirementID: "sr_12770_a", ScopeID: scopeA, ScopeIDHash: sha256HexString(scopeA)},
		},
		ReasonCode:         retirementstore.RetirementReasonOperatorRetired,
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

	// Capture EXPLAIN for ClaimNextPending selection subquery with pending row present.
	claimSelectSQL := `EXPLAIN (ANALYZE, BUFFERS) SELECT retirement_id FROM scope_retirements
		WHERE state = 'pending'
		  AND (claim_until IS NULL OR claim_until <= NOW())
		  AND (next_attempt_at IS NULL OR next_attempt_at <= NOW())
		ORDER BY COALESCE(next_attempt_at, requested_at) ASC, requested_at ASC
		LIMIT 1`
	t.Logf("EXPLAIN claim_select default:\n%s\nEXPLAIN claim_select enable_seqscan=off:\n%s",
		explainLive(t, ctx, database, claimSelectSQL),
		explainNoSeqScanLive(t, ctx, database, claimSelectSQL))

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
	if err := store.RecordGraphRetracted(ctx, "sr_12770_a", "reducer-worker-1", 3, 5, "complete"); err != nil {
		t.Fatalf("RecordGraphRetracted: %v", err)
	}
	completed, err := store.PurgeStandaloneScope(ctx, "sr_12770_a", "reducer-worker-1")
	if err != nil {
		t.Fatalf("PurgeStandaloneScope: %v", err)
	}
	if completed.State != ScopeRetirementStateComplete || completed.Phase != ScopeRetirementPhaseComplete || completed.RetiredAt == nil {
		t.Fatalf("completed record = %+v, want complete/complete with retired_at", completed)
	}
	if completed.RowsDeleted["ingestion_scopes"] != 1 ||
		completed.RowsDeleted["shared_projection_intents"] != 1 ||
		completed.RowsDeleted["workflow_work_items"] != 1 ||
		completed.RowsDeleted["vulnerability_source_state_packages"] != 1 {
		t.Fatalf("unexpected rows_deleted ledger: %+v", completed.RowsDeleted)
	}

	// 5. Verify zero residue for scopeA and exact field-by-field content
	// preservation for sibling scopeB!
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
		{"vulnerability_source_state_packages", "scope_id"},
	} {
		q := "SELECT count(*) FROM " + check.table + " WHERE " + check.col + " = $1"
		if gotA := countLive(t, ctx, database, q, scopeA); gotA != 0 {
			t.Errorf("residue for retired scopeA in %s: %d rows", check.table, gotA)
		}
		if gotB := countLive(t, ctx, database, q, scopeB); gotB != 1 {
			t.Errorf("sibling scopeB damaged in %s: got %d rows, want 1", check.table, gotB)
		}
	}
	assertSiblingScopeBContentIntact(t, ctx, database, scopeB, genB)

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

func assertSiblingScopeBContentIntact(t *testing.T, ctx context.Context, database *sql.DB, scopeB, genB string) {
	t.Helper()
	var gotGen, gotStatus string
	if err := database.QueryRowContext(ctx,
		`SELECT active_generation_id, status FROM ingestion_scopes WHERE scope_id = $1`, scopeB,
	).Scan(&gotGen, &gotStatus); err != nil || gotGen != genB || gotStatus != "active" {
		t.Fatalf("scopeB ingestion_scopes = (%q, %q, %v), want (%q, active)", gotGen, gotStatus, err, genB)
	}
	var gotFactID, gotPayload string
	if err := database.QueryRowContext(ctx,
		`SELECT fact_id, payload::text FROM fact_records WHERE scope_id = $1`, scopeB,
	).Scan(&gotFactID, &gotPayload); err != nil || gotFactID != "fact-b" || !strings.Contains(gotPayload, `"marker"`) {
		t.Fatalf("scopeB fact_records = (%q, %q, %v), want fact-b with marker payload", gotFactID, gotPayload, err)
	}
	var gotPkgName string
	if err := database.QueryRowContext(ctx,
		`SELECT package_name FROM sbom_components_current WHERE scope_id = $1`, scopeB,
	).Scan(&gotPkgName); err != nil || gotPkgName != "pkg-b" {
		t.Fatalf("scopeB sbom_components_current package_name = (%q, %v), want pkg-b", gotPkgName, err)
	}
	var gotVulnPkg, gotVulnEco string
	if err := database.QueryRowContext(ctx,
		`SELECT ecosystem, package_name FROM vulnerability_source_state_packages WHERE scope_id = $1`, scopeB,
	).Scan(&gotVulnEco, &gotVulnPkg); err != nil || gotVulnEco != "npm" || gotVulnPkg != "pkg-b" {
		t.Fatalf("scopeB vulnerability_source_state_packages = (%q, %q, %v), want (npm, pkg-b)", gotVulnEco, gotVulnPkg, err)
	}
	var gotDeadMsg string
	if err := database.QueryRowContext(ctx,
		`SELECT failure_message FROM collector_generation_dead_letters WHERE scope_id = $1`, scopeB,
	).Scan(&gotDeadMsg); err != nil || gotDeadMsg != "boom-b" {
		t.Fatalf("scopeB dead_letters failure_message = (%q, %v), want boom-b", gotDeadMsg, err)
	}
	var gotAckReason string
	if err := database.QueryRowContext(ctx,
		`SELECT reason FROM collector_terminal_failure_acknowledgements WHERE scope_id = $1`, scopeB,
	).Scan(&gotAckReason); err != nil || gotAckReason != "known orphan-b" {
		t.Fatalf("scopeB ack reason = (%q, %v), want known orphan-b", gotAckReason, err)
	}
	var gotWaitFP string
	if err := database.QueryRowContext(ctx,
		`SELECT missing_fingerprint FROM reducer_readiness_waits WHERE scope_id = $1`, scopeB,
	).Scan(&gotWaitFP); err != nil || gotWaitFP != "fp-b" {
		t.Fatalf("scopeB readiness wait fp = (%q, %v), want fp-b", gotWaitFP, err)
	}
}

func TestScopeRetirementsPurgeRefusesLiveWorkAdmittedAfterFenceLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "scope_retire_f3",
		"set ESHU_POSTGRES_DSN to run standalone scope retirement live-work re-validation test")

	store := NewScopeRetirementStore(SQLDB{DB: database}, SQLDB{DB: database})
	now := time.Now().UTC()
	scopeA := "oci-registry://ghcr.io/acme/late-work"
	genA := "gen-late-1"
	seedStandaloneScopeLive(t, ctx, database, scopeA, "container_registry_repository", "oci_registry", nil, genA, "active", now)

	_, err := store.FenceScopes(ctx, ScopeRetirementFenceRequest{
		Items:              []ScopeRetirementMarkItem{{RetirementID: "sr_f3_1", ScopeID: scopeA, ScopeIDHash: sha256HexString(scopeA)}},
		ReasonCode:         retirementstore.RetirementReasonOperatorRetired,
		ReasonHash:         sha256HexString("orphan"),
		ActorClass:         "operator",
		ActorIDHash:        sha256HexString("op-1"),
		IdempotencyKeyHash: sha256HexString("idem-f3"),
	})
	if err != nil {
		t.Fatalf("FenceScopes: %v", err)
	}
	claimed, err := store.ClaimNextPending(ctx, "worker-f3", 5*time.Minute)
	if err != nil || claimed == nil {
		t.Fatalf("ClaimNextPending = (%+v, %v)", claimed, err)
	}

	// Case 1: New pending generation admitted between FenceScopes and PurgeStandaloneScope.
	execLive(t, ctx, database, `INSERT INTO scope_generations
		(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
		VALUES ('gen-late-2', $1, 'snapshot', $2, $2, 'pending', '{}'::jsonb)`, scopeA, now)
	if _, err := store.PurgeStandaloneScope(ctx, "sr_f3_1", "worker-f3"); !errors.Is(err, ErrScopeRetirementLiveWorkAdmitted) {
		t.Fatalf("PurgeStandaloneScope with late pending gen err = %v, want ErrScopeRetirementLiveWorkAdmitted", err)
	}
	if got := countLive(t, ctx, database, `SELECT count(*) FROM ingestion_scopes WHERE scope_id = $1`, scopeA); got != 1 {
		t.Fatalf("scopeA deleted despite late pending generation: count=%d", got)
	}
	if got := countLive(t, ctx, database, `SELECT count(*) FROM scope_generations WHERE generation_id = 'gen-late-2' AND status = 'pending'`); got != 1 {
		t.Fatalf("late pending generation did not survive purge refusal: count=%d", got)
	}
	execLive(t, ctx, database, `UPDATE scope_generations SET status = 'superseded' WHERE generation_id = 'gen-late-2'`)

	// Case 2: New pending fact_work_item admitted between FenceScopes and PurgeStandaloneScope.
	execLive(t, ctx, database, `INSERT INTO fact_work_items
		(work_item_id, scope_id, generation_id, stage, domain, status, attempt_count, next_attempt_at, created_at, updated_at)
		VALUES ('fwi-late-1', $1, $2, 'projector', 'oci', 'pending', 0, $3, $3, $3)`, scopeA, genA, now)
	if _, err := store.PurgeStandaloneScope(ctx, "sr_f3_1", "worker-f3"); !errors.Is(err, ErrScopeRetirementLiveWorkAdmitted) {
		t.Fatalf("PurgeStandaloneScope with late pending fact_work_item err = %v, want ErrScopeRetirementLiveWorkAdmitted", err)
	}
	if got := countLive(t, ctx, database, `SELECT count(*) FROM fact_work_items WHERE work_item_id = 'fwi-late-1' AND status = 'pending'`); got != 1 {
		t.Fatalf("late pending fact_work_item did not survive purge refusal: count=%d", got)
	}

	// Case 3: Retrying fact_work_item admitted between FenceScopes and PurgeStandaloneScope
	// must also refuse purge (N1 regression: retrying is non-terminal live work).
	execLive(t, ctx, database, `UPDATE fact_work_items SET status = 'retrying' WHERE work_item_id = 'fwi-late-1'`)
	if _, err := store.PurgeStandaloneScope(ctx, "sr_f3_1", "worker-f3"); !errors.Is(err, ErrScopeRetirementLiveWorkAdmitted) {
		t.Fatalf("PurgeStandaloneScope with late retrying fact_work_item err = %v, want ErrScopeRetirementLiveWorkAdmitted", err)
	}
	if got := countLive(t, ctx, database, `SELECT count(*) FROM fact_work_items WHERE work_item_id = 'fwi-late-1' AND status = 'retrying'`); got != 1 {
		t.Fatalf("late retrying fact_work_item did not survive purge refusal: count=%d", got)
	}

	// Case 4: Retrying fact_work_item must also refuse FenceScopes on a fresh scope.
	scopeRetry := "oci-registry://ghcr.io/acme/retrying-fence"
	genRetry := "gen-retry-fence-1"
	seedStandaloneScopeLive(t, ctx, database, scopeRetry, "container_registry_repository", "oci_registry", nil, genRetry, "active", now)
	execLive(t, ctx, database, `INSERT INTO fact_work_items
		(work_item_id, scope_id, generation_id, stage, domain, status, attempt_count, next_attempt_at, created_at, updated_at)
		VALUES ('fwi-retry-fence-1', $1, $2, 'projector', 'oci', 'retrying', 1, $3, $3, $3)`, scopeRetry, genRetry, now)
	if _, err := store.FenceScopes(ctx, ScopeRetirementFenceRequest{
		Items:              []ScopeRetirementMarkItem{{RetirementID: "sr_f3_retry", ScopeID: scopeRetry, ScopeIDHash: sha256HexString(scopeRetry)}},
		ReasonCode:         retirementstore.RetirementReasonOperatorRetired,
		ReasonHash:         sha256HexString("orphan"),
		ActorClass:         "operator",
		ActorIDHash:        sha256HexString("op-1"),
		IdempotencyKeyHash: sha256HexString("idem-f3-retry"),
	}); !errors.Is(err, ErrScopeRetirementLiveWork) {
		t.Fatalf("FenceScopes with retrying fact_work_item err = %v, want ErrScopeRetirementLiveWork", err)
	}

	rec, err := store.GetByID(ctx, "sr_f3_1")
	if err != nil || rec == nil || rec.State != ScopeRetirementStatePending {
		t.Fatalf("tombstone state after refusal = (%+v, %v), want pending", rec, err)
	}

	// Once live work settles to terminal status, PurgeStandaloneScope succeeds cleanly.
	execLive(t, ctx, database, `UPDATE fact_work_items SET status = 'succeeded' WHERE work_item_id = 'fwi-late-1'`)
	completed, err := store.PurgeStandaloneScope(ctx, "sr_f3_1", "worker-f3")
	if err != nil || completed.State != ScopeRetirementStateComplete {
		t.Fatalf("PurgeStandaloneScope after live work settled = (%+v, %v), want complete", completed, err)
	}
}

func TestScopeRetirementsAccumulateGraphCountsAcrossRetriesLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "scope_retire_f7",
		"set ESHU_POSTGRES_DSN to run standalone scope retirement cumulative graph count test")

	store := NewScopeRetirementStore(SQLDB{DB: database}, SQLDB{DB: database})
	now := time.Now().UTC()
	scopeA := "pkg-registry://npm/retry-counts"
	seedStandaloneScopeLive(t, ctx, database, scopeA, "package_registry", "package_registry", nil, "gen-f7-1", "active", now)

	_, err := store.FenceScopes(ctx, ScopeRetirementFenceRequest{
		Items:              []ScopeRetirementMarkItem{{RetirementID: "sr_f7_1", ScopeID: scopeA, ScopeIDHash: sha256HexString(scopeA)}},
		ReasonCode:         retirementstore.RetirementReasonOperatorRetired,
		ReasonHash:         sha256HexString("orphan"),
		ActorClass:         "operator",
		ActorIDHash:        sha256HexString("op-1"),
		IdempotencyKeyHash: sha256HexString("idem-f7"),
	})
	if err != nil {
		t.Fatalf("FenceScopes: %v", err)
	}
	if _, err := store.ClaimNextPending(ctx, "worker-1", 5*time.Minute); err != nil {
		t.Fatalf("first ClaimNextPending: %v", err)
	}
	if err := store.RecordGraphRetracted(ctx, "sr_f7_1", "worker-1", 3, 5, "complete"); err != nil {
		t.Fatalf("first RecordGraphRetracted: %v", err)
	}
	if err := store.ScheduleRetry(ctx, "sr_f7_1", "worker-1", "postgres_purge_failed", 0); err != nil {
		t.Fatalf("ScheduleRetry: %v", err)
	}

	reclaimed, err := store.ClaimNextPending(ctx, "worker-2", 5*time.Minute)
	if err != nil || reclaimed == nil || reclaimed.AttemptCount != 2 {
		t.Fatalf("reclaim = (%+v, %v), want AttemptCount=2", reclaimed, err)
	}
	if err := store.RecordGraphRetracted(ctx, "sr_f7_1", "worker-2", 0, 0, "complete"); err != nil {
		t.Fatalf("retry RecordGraphRetracted(0,0): %v", err)
	}
	got, err := store.GetByID(ctx, "sr_f7_1")
	if err != nil || got == nil {
		t.Fatalf("GetByID: (%+v, %v)", got, err)
	}
	if got.GraphNodesDeleted != 3 || got.GraphRelationshipsDeleted != 5 {
		t.Fatalf("cumulative graph counts = (%d, %d), want (3, 5)", got.GraphNodesDeleted, got.GraphRelationshipsDeleted)
	}
}

func TestScopeRetirementsConcurrentClaimAndStaleLeaseLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "scope_retire_f5",
		"set ESHU_POSTGRES_DSN to run standalone scope retirement concurrency test")

	store := NewScopeRetirementStore(SQLDB{DB: database}, SQLDB{DB: database})
	now := time.Now().UTC()
	scopeA := "oci-registry://ghcr.io/acme/race-claim"
	seedStandaloneScopeLive(t, ctx, database, scopeA, "container_registry_repository", "oci_registry", nil, "gen-f5-1", "active", now)

	_, err := store.FenceScopes(ctx, ScopeRetirementFenceRequest{
		Items:              []ScopeRetirementMarkItem{{RetirementID: "sr_f5_1", ScopeID: scopeA, ScopeIDHash: sha256HexString(scopeA)}},
		ReasonCode:         retirementstore.RetirementReasonOperatorRetired,
		ReasonHash:         sha256HexString("race test"),
		ActorClass:         "operator",
		ActorIDHash:        sha256HexString("op-1"),
		IdempotencyKeyHash: sha256HexString("idem-f5"),
	})
	if err != nil {
		t.Fatalf("FenceScopes: %v", err)
	}

	// Part A: 8 goroutines racing ClaimNextPending behind a start barrier.
	const workers = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	type outcome struct {
		owner string
		rec   *ScopeRetirementRecord
		err   error
	}
	results := make([]outcome, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			owner := fmt.Sprintf("racer-%d", idx)
			<-start
			rec, claimErr := store.ClaimNextPending(ctx, owner, 5*time.Minute)
			results[idx] = outcome{owner: owner, rec: rec, err: claimErr}
		}(i)
	}
	close(start)
	wg.Wait()

	var winnerOwner string
	winners := 0
	for _, r := range results {
		if r.err != nil {
			t.Fatalf("worker %s ClaimNextPending error: %v", r.owner, r.err)
		}
		if r.rec != nil {
			winners++
			winnerOwner = r.owner
		}
	}
	if winners != 1 {
		t.Fatalf("concurrent ClaimNextPending winners = %d, want exactly 1", winners)
	}

	// Part B: Expire lease, worker B reclaims, stale winner A's mutations all fail
	// with ErrScopeRetirementLeaseLost while worker B completes cleanly.
	execLive(t, ctx, database, `UPDATE scope_retirements SET claim_until = NOW() - INTERVAL '1 minute' WHERE retirement_id = 'sr_f5_1'`)

	workerB := "reclaimer-b"
	reclaimed, err := store.ClaimNextPending(ctx, workerB, 5*time.Minute)
	if err != nil || reclaimed == nil || reclaimed.RetirementID != "sr_f5_1" || reclaimed.AttemptCount != 2 {
		t.Fatalf("worker B reclaim = (%+v, %v), want sr_f5_1 attempt 2", reclaimed, err)
	}

	if err := store.RecordGraphRetracted(ctx, "sr_f5_1", winnerOwner, 99, 99, "stale"); !errors.Is(err, ErrScopeRetirementLeaseLost) {
		t.Fatalf("stale RecordGraphRetracted err = %v, want ErrScopeRetirementLeaseLost", err)
	}
	if err := store.ScheduleRetry(ctx, "sr_f5_1", winnerOwner, "stale_err", time.Minute); !errors.Is(err, ErrScopeRetirementLeaseLost) {
		t.Fatalf("stale ScheduleRetry err = %v, want ErrScopeRetirementLeaseLost", err)
	}
	if _, err := store.PurgeStandaloneScope(ctx, "sr_f5_1", winnerOwner); !errors.Is(err, ErrScopeRetirementLeaseLost) {
		t.Fatalf("stale PurgeStandaloneScope err = %v, want ErrScopeRetirementLeaseLost", err)
	}

	if err := store.RecordGraphRetracted(ctx, "sr_f5_1", workerB, 2, 4, "complete"); err != nil {
		t.Fatalf("worker B RecordGraphRetracted: %v", err)
	}
	completed, err := store.PurgeStandaloneScope(ctx, "sr_f5_1", workerB)
	if err != nil || completed.State != ScopeRetirementStateComplete || completed.GraphNodesDeleted != 2 || completed.GraphRelationshipsDeleted != 4 {
		t.Fatalf("worker B PurgeStandaloneScope = (%+v, %v), want complete with counts (2,4)", completed, err)
	}
}

func standaloneScopeCensusUnclassified(ctx context.Context, database *sql.DB) ([]RetirementCensusHit, []string, error) {
	var schema string
	if err := database.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
		return nil, nil, fmt.Errorf("standalone census current schema: %w", err)
	}
	rolled, err := scanLiveSchemaRetirementHits(ctx, database, schema)
	if err != nil {
		return nil, nil, err
	}
	dispositions := retirement.StandaloneScopeTableDispositions()
	var unclassified []RetirementCensusHit
	for _, hit := range rolled {
		if _, ok := dispositions[hit.Table]; !ok {
			unclassified = append(unclassified, *hit)
		}
	}
	sort.Slice(unclassified, func(i, j int) bool { return unclassified[i].Table < unclassified[j].Table })

	var stale []string
	for table, entry := range dispositions {
		if _, ok := rolled[table]; ok || entry.InvisibleToScan {
			continue
		}
		stale = append(stale, table)
	}
	sort.Strings(stale)
	return unclassified, stale, nil
}

func scanLiveSchemaRetirementHits(ctx context.Context, database *sql.DB, schema string) (map[string]*RetirementCensusHit, error) {
	hits := make(map[string]*RetirementCensusHit)
	colRows, err := database.QueryContext(ctx, retirementCensusColumnHitsSQL, schema)
	if err != nil {
		return nil, fmt.Errorf("standalone census column hits: %w", err)
	}
	defer func() { _ = colRows.Close() }()
	for colRows.Next() {
		var table, cols string
		if err := colRows.Scan(&table, &cols); err != nil {
			return nil, fmt.Errorf("standalone census column scan: %w", err)
		}
		hits[table] = &RetirementCensusHit{Table: table, Columns: parseCensusColumns(cols)}
	}
	if err := colRows.Err(); err != nil {
		return nil, err
	}
	fkRows, err := database.QueryContext(ctx, retirementCensusForeignKeyHitsSQL, schema, retirementCensusParents)
	if err != nil {
		return nil, fmt.Errorf("standalone census fk hits: %w", err)
	}
	defer func() { _ = fkRows.Close() }()
	for fkRows.Next() {
		var table string
		if err := fkRows.Scan(&table); err != nil {
			return nil, fmt.Errorf("standalone census fk scan: %w", err)
		}
		hit, ok := hits[table]
		if !ok {
			hit = &RetirementCensusHit{Table: table}
			hits[table] = hit
		}
		hit.ViaForeignKey = true
	}
	if err := fkRows.Err(); err != nil {
		return nil, err
	}
	partRows, err := database.QueryContext(ctx, retirementCensusPartitionParentsSQL, schema)
	if err != nil {
		return nil, fmt.Errorf("standalone census partition parents: %w", err)
	}
	defer func() { _ = partRows.Close() }()
	parents := make(map[string]string)
	for partRows.Next() {
		var child, parent string
		if err := partRows.Scan(&child, &parent); err != nil {
			return nil, fmt.Errorf("standalone census partition scan: %w", err)
		}
		parents[child] = parent
	}
	if err := partRows.Err(); err != nil {
		return nil, err
	}
	rolled := make(map[string]*RetirementCensusHit)
	for table, hit := range hits {
		if parent, ok := parents[table]; ok {
			table = parent
		}
		merged, ok := rolled[table]
		if !ok {
			merged = &RetirementCensusHit{Table: table}
			rolled[table] = merged
		}
		merged.Columns = mergeCensusColumns(merged.Columns, hit.Columns)
		merged.ViaForeignKey = merged.ViaForeignKey || hit.ViaForeignKey
	}
	return rolled, nil
}

func TestStandaloneScopeCensusClassifiesEveryTableLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "standalone_census",
		"set ESHU_POSTGRES_DSN to run standalone scope retirement census proof")

	unclassified, stale, err := standaloneScopeCensusUnclassified(ctx, database)
	if err != nil {
		t.Fatalf("standaloneScopeCensusUnclassified: %v", err)
	}
	if len(unclassified) != 0 || len(stale) != 0 {
		t.Fatalf("standalone census mismatch: unclassified=%+v stale=%v", unclassified, stale)
	}

	// Seeded violation RED/GREEN sensitivity proof.
	execLive(t, ctx, database, `CREATE TABLE standalone_census_probe (id BIGSERIAL PRIMARY KEY, scope_id TEXT NOT NULL)`)
	unclassified, _, err = standaloneScopeCensusUnclassified(ctx, database)
	if err != nil {
		t.Fatalf("standaloneScopeCensusUnclassified with probe: %v", err)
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
	unclassified, stale, err = standaloneScopeCensusUnclassified(ctx, database)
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

func explainNoSeqScanLive(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) string {
	t.Helper()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin read-only explain tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SET LOCAL enable_seqscan = off`); err != nil {
		t.Fatalf("set enable_seqscan=off: %v", err)
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("explain no-seqscan %q: %v", query, err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan explain no-seqscan: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("explain no-seqscan rows: %v", err)
	}
	return strings.Join(lines, "\n")
}

func queryIndexDefsLive(t *testing.T, ctx context.Context, db *sql.DB) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, `SELECT tablename, indexname, indexdef
		FROM pg_indexes
		WHERE schemaname = current_schema()
		  AND tablename IN ('scope_retirements', 'ingestion_scopes', 'scope_generations', 'fact_work_items', 'workflow_work_items')
		ORDER BY tablename, indexname`)
	if err != nil {
		t.Fatalf("query pg_indexes: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var tbl, name, def string
		if err := rows.Scan(&tbl, &name, &def); err != nil {
			t.Fatalf("scan pg_indexes: %v", err)
		}
		lines = append(lines, fmt.Sprintf("%s.%s: %s", tbl, name, def))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("pg_indexes rows: %v", err)
	}
	return strings.Join(lines, "\n")
}
