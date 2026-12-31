// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Live proof for issue #11918. It runs only against the disposable PostgreSQL
// named by ESHU_BACKFILL_BOUNDS_PROOF_DSN with
// ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE=1.
package backfill_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11918 disposable PostgreSQL 18 proof that LatestGenerationCTE, ActiveRepositoryGenerationsQuery, and ListArgoCDBearingPartitionsQuery produce 0/0 EXCEPT ALL differentials against their legacy shapes, that ListArgoCDBearingPartitionsQuery keeps fact_records_scope_generation_idx with (scope_id, generation_id, fact_kind) in Index Cond under both force_custom_plan and force_generic_plan, and that PublishDeferredBackfillPartitions probes active generations before taking exclusive repository advisory locks while skipping advanced generations and withholding stale memos for mutated pending generations; enrolled in the live-postgres-readiness runner; wall time is logged, not gated
//eshu:readiness:env ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE ESHU_BACKFILL_BOUNDS_PROOF_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	lockstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/lock"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/phase"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const legacy11918LatestGenerationCTE = `WITH latest_generations AS (
    SELECT DISTINCT ON (generation.scope_id)
        generation.scope_id,
        COALESCE(scope.active_generation_id, generation.generation_id) AS generation_id
    FROM scope_generations AS generation
    LEFT JOIN ingestion_scopes AS scope ON scope.scope_id = generation.scope_id
    ORDER BY generation.scope_id, generation.ingested_at DESC, generation.generation_id DESC
)`

const legacy11918ActiveRepositoryGenerationsQuery = legacy11918LatestGenerationCTE + `
SELECT DISTINCT ON (repo_id) repo_id, fact.scope_id, fact.generation_id
FROM (
    SELECT COALESCE(NULLIF(BTRIM(fact.payload->>'repo_id'), ''), NULLIF(BTRIM(fact.payload->>'graph_id'), ''), NULLIF(BTRIM(fact.payload->>'name'), ''), '') AS repo_id,
           fact.scope_id, fact.generation_id, fact.observed_at, fact.fact_id
    FROM fact_records AS fact
    JOIN latest_generations AS latest ON latest.scope_id = fact.scope_id AND latest.generation_id = fact.generation_id
    LEFT JOIN ingestion_scopes AS scope ON scope.scope_id = fact.scope_id
    WHERE fact.fact_kind = 'repository'
      AND (scope.scope_kind NOT IN ('ci_cd_run', 'cluster', 'container_registry_repository', 'documentation_source', 'event_trigger', 'jira_site', 'package_registry', 'pagerduty_account', 'region', 'repository_ref', 'sbom_attestation', 'scanner_worker', 'security_alert', 'state_snapshot', 'vault_cluster', 'vulnerability_intelligence') OR scope.scope_kind IS NULL)
) AS fact
WHERE repo_id <> ''
ORDER BY repo_id, observed_at DESC, fact_id DESC`

const legacy11918ListArgoCDBearingPartitionsQuery = legacy11918LatestGenerationCTE + `
SELECT DISTINCT fact.scope_id, fact.generation_id
FROM fact_records AS fact
JOIN (SELECT * FROM unnest($1::text[], $2::text[]) AS requested(scope_id, generation_id)) AS requested
  ON requested.scope_id = fact.scope_id AND requested.generation_id = fact.generation_id
JOIN latest_generations AS latest
  ON latest.scope_id = fact.scope_id AND latest.generation_id = fact.generation_id
WHERE latest.generation_id IS NOT NULL
  AND fact.fact_kind IN ('content', 'file', 'gcp_cloud_relationship')
  AND (
    lower(fact.payload::text) LIKE '%argoproj.io%'
    OR (jsonb_typeof(fact.payload -> 'parsed_file_data' -> 'argocd_applicationsets') = 'array' AND jsonb_array_length(fact.payload -> 'parsed_file_data' -> 'argocd_applicationsets') > 0)
    OR (jsonb_typeof(fact.payload -> 'parsed_file_data' -> 'argocd_applications') = 'array' AND jsonb_array_length(fact.payload -> 'parsed_file_data' -> 'argocd_applications') > 0)
    OR lower(COALESCE(fact.payload ->> 'artifact_type', '')) = 'argocd'
  )`

func assertSymmetricExceptAllZero(t *testing.T, ctx context.Context, database *sql.DB, label, leftQuery, rightQuery string, args ...any) {
	t.Helper()
	left := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(leftQuery), ";"))
	right := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rightQuery), ";"))
	var leftOnly, rightOnly int
	if err := database.QueryRowContext(ctx, "SELECT count(*) FROM (("+left+") EXCEPT ALL ("+right+")) AS d", args...).Scan(&leftOnly); err != nil {
		t.Fatalf("%s EXCEPT ALL (left-right): %v", label, err)
	}
	if err := database.QueryRowContext(ctx, "SELECT count(*) FROM (("+right+") EXCEPT ALL ("+left+")) AS d", args...).Scan(&rightOnly); err != nil {
		t.Fatalf("%s EXCEPT ALL (right-left): %v", label, err)
	}
	if leftOnly != 0 || rightOnly != 0 {
		t.Fatalf("%s EXCEPT ALL mismatch: left_only=%d right_only=%d (want 0/0)", label, leftOnly, rightOnly)
	}
}

var (
	// factRecordsSeqScanPattern captures the leaf name and total cost of every
	// Seq Scan node over a fact_records table or partition leaf.
	factRecordsSeqScanPattern = regexp.MustCompile(`Seq Scan on (fact_records\w*) [^\n]*\(cost=[0-9.]+\.\.([0-9.]+) `)
	// factRecordsLeafIndexScanPattern matches an index scan over a leaf's
	// (scope_id, generation_id, ...) index; the baseline ships those only as
	// per-leaf indexes, so the parent index name no longer appears in a plan.
	factRecordsLeafIndexScanPattern = regexp.MustCompile(`Index (?:Only )?Scan using fact_records_\w*scope_id_generation_id\w* on fact_records_\w+`)
)

func checkArgoCDProbePlan(plan string) error {
	// fact_records is LIST-partitioned by domain_family, so the probe fans out
	// to every leaf. A leaf with no pages (cost=0.00..0.00) has nothing to scan
	// and the planner prices it as a free Seq Scan; only a Seq Scan that costs
	// something is a table scan of fact data.
	for _, match := range factRecordsSeqScanPattern.FindAllStringSubmatch(plan, -1) {
		if match[2] != "0.00" {
			return fmt.Errorf("plan Seq Scans %s (total cost %s)", match[1], match[2])
		}
	}
	if strings.Contains(plan, "Seq Scan on scope_generations") {
		return fmt.Errorf("plan Seq Scans scope_generations")
	}
	if !factRecordsLeafIndexScanPattern.MatchString(plan) {
		return fmt.Errorf("plan did not use a fact_records partition-leaf scope/generation index")
	}
	if !strings.Contains(plan, "scope_id = ANY (") {
		return fmt.Errorf("latest_generations did not bound scope_id = ANY (...)")
	}
	for _, line := range strings.Split(plan, "\n") {
		if strings.Contains(line, "Index Cond:") &&
			strings.Contains(line, "scope_id") &&
			strings.Contains(line, "generation_id") &&
			strings.Contains(line, "fact_kind") {
			return nil
		}
	}
	return fmt.Errorf("fact_records_scope_generation_idx missing (scope_id, generation_id, fact_kind) in Index Cond")
}

func seedLiveScopeGen(t *testing.T, ctx context.Context, database *sql.DB, scopeID, scopeKind, genID, status string, activePtr sql.NullString, at time.Time) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ($1, $2, 'git', $1, 'git', 'p0', $3, $3, 'active', $4)`, scopeID, scopeKind, at, activePtr); err != nil {
		t.Fatalf("seed scope %s: %v", scopeID, err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ($1, $2, 'snapshot', $3, $3, $4)`, genID, scopeID, at, status); err != nil {
		t.Fatalf("seed gen %s: %v", genID, err)
	}
}

func seed11918ArgoCDPartitions(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	at := time.Date(2026, time.November, 2, 0, 0, 0, 0, time.UTC)
	seeds := []struct{ scopeID, scopeKind, genID, factKind, payload string }{
		{"git-repository-scope:repo-argo-url", "repository", "gen-argo-url", "content", `{"repo_id":"repo-argo-url","content":"apiVersion: ArgoProj.IO/v1alpha1\nkind: ApplicationSet"}`},
		{"git-repository-scope:repo-argo-appset", "repository", "gen-argo-appset", "file", `{"repo_id":"repo-argo-appset","parsed_file_data":{"argocd_applicationsets":[{"name":"appset-1"}],"argocd_applications":[]}}`},
		{"git-repository-scope:repo-argo-app", "repository", "gen-argo-app", "file", `{"repo_id":"repo-argo-app","parsed_file_data":{"argocd_applicationsets":null,"argocd_applications":[{"name":"app-1"}]}}`},
		{"git-repository-scope:repo-argo-artifact", "repository", "gen-argo-artifact", "content", `{"repo_id":"repo-argo-artifact","artifact_type":"ArgoCD","content":"plain"}`},
		{"gcp:project:argo-gcp:relationship:global", "account", "gen-argo-gcp", "gcp_cloud_relationship", `{"source_full_resource_name":"svc","target_full_resource_name":"argoproj.io/app"}`},
		{"git-repository-scope:repo-nonargo-empty", "repository", "gen-nonargo-empty", "file", `{"repo_id":"repo-nonargo-empty","artifact_type":"terraform","parsed_file_data":{"argocd_applications":[],"argocd_applicationsets":null}}`},
		{"git-repository-scope:repo-nonargo-scalar", "repository", "gen-nonargo-scalar", "file", `{"repo_id":"repo-nonargo-scalar","parsed_file_data":{"argocd_applications":"scalar","argocd_applicationsets":42}}`},
		{"git-repository-scope:repo-argo-superseded", "repository", "gen-argo-sup-v2", "file", `{"repo_id":"repo-argo-superseded","parsed_file_data":{"argocd_applications":[]}}`},
		{"git-repository-scope:repo-pinned-older", "repository", "gen-pinned-v1", "file", `{"repo_id":"repo-pinned-older","parsed_file_data":{"argocd_applications":[]}}`},
	}
	for i, s := range seeds {
		seedLiveScopeGen(t, ctx, database, s.scopeID, s.scopeKind, s.genID, "active", sql.NullString{String: s.genID, Valid: true}, at)
		if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, $4, fact_domain_family($4), $1, 'git', $1, $5, $5, $6::jsonb)`,
			fmt.Sprintf("f11918-%d", i), s.scopeID, s.genID, s.factKind, at, s.payload); err != nil {
			t.Fatalf("seed fact %s: %v", s.genID, err)
		}
	}
	for _, stmt := range []string{
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
		 VALUES ('gen-argo-sup-v1', 'git-repository-scope:repo-argo-superseded', 'snapshot', $1::timestamptz - interval '1 hour', $1::timestamptz - interval '1 hour', 'superseded')`,
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
		 VALUES ('f11918-sup-argo', 'git-repository-scope:repo-argo-superseded', 'gen-argo-sup-v1', 'content', fact_domain_family('content'), 'f-sup', 'git', 'f-sup', $1, $1, '{"content":"argoproj.io/v1alpha1"}'::jsonb)`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
		 VALUES ('gen-pinned-v2-pending', 'git-repository-scope:repo-pinned-older', 'snapshot', $1::timestamptz + interval '1 hour', $1::timestamptz + interval '1 hour', 'pending')`,
	} {
		if _, err := database.ExecContext(ctx, stmt, at); err != nil {
			t.Fatalf("seed extra 11918 row: %v", err)
		}
	}
	if _, err := database.ExecContext(ctx, `ANALYZE ingestion_scopes; ANALYZE scope_generations; ANALYZE fact_records;`); err != nil {
		t.Fatalf("analyze 11918: %v", err)
	}
}

type interceptExecQueryer struct {
	db.ExecQueryer
	onQuery func(query string, args []any)
}

func (w interceptExecQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if w.onQuery != nil {
		w.onQuery(query, args)
	}
	return w.ExecQueryer.QueryContext(ctx, query, args...)
}

type interceptBeginner struct {
	db.Beginner
	onBegin func()
	onTxQ   func(query string)
}

func (b interceptBeginner) Begin(ctx context.Context) (db.Transaction, error) {
	if b.onBegin != nil {
		b.onBegin()
	}
	tx, err := b.Beginner.Begin(ctx)
	if err != nil || b.onTxQ == nil {
		return tx, err
	}
	return interceptTx{Transaction: tx, onQuery: b.onTxQ}, nil
}

type interceptTx struct {
	db.Transaction
	onQuery func(query string)
}

func (t interceptTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	t.onQuery(query)
	return t.Transaction.QueryContext(ctx, query, args...)
}

func newLiveBackfillStore(database *sql.DB) backfill.Store {
	store := backfill.NewStore(postgres.SQLDB{DB: database})
	store.NewPhaseStore = func(tx db.Transaction) backfill.PhaseStore {
		return phase.NewGraphProjectionPhaseStateStore(tx)
	}
	return store
}

func countRows(t *testing.T, ctx context.Context, database *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := database.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
		t.Fatalf("countRows(%s): %v", query, err)
	}
	return n
}

func TestBackfillMemoProbeAndAdvisoryLockStallLiveProof(t *testing.T) {
	dsn := backfillBoundsProofDSN(t)
	ctx, database := postgresproof.OpenDisposableBootstrapDatabase(
		t, dsn, os.Getenv("ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE"), 10*time.Minute,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		},
	)
	database.SetMaxOpenConns(8)
	database.SetMaxIdleConns(8)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	seedSkewedScopeFilterCorpus(t, ctx, database)
	seed11918ArgoCDPartitions(t, ctx, database)
	sqlDB := postgres.SQLDB{DB: database}

	// 1. 0/0 EXCEPT ALL differentials across all rewritten SQL queries.
	assertSymmetricExceptAllZero(t, ctx, database, "LatestGenerationCTE",
		backfill.LatestGenerationCTE+"\nSELECT scope_id, generation_id FROM latest_generations",
		legacy11918LatestGenerationCTE+"\nSELECT scope_id, generation_id FROM latest_generations")
	assertSymmetricExceptAllZero(t, ctx, database, "ActiveRepositoryGenerationsQuery",
		backfill.ActiveRepositoryGenerationsQuery, legacy11918ActiveRepositoryGenerationsQuery)

	gotGen, gotStatus, err := backfill.LoadActiveGenerationStateForScope(ctx, sqlDB, "git-repository-scope:repo-pinned-older")
	if err != nil || gotGen != "gen-pinned-v1" || gotStatus != "active" {
		t.Fatalf("LoadActiveGenerationStateForScope(repo-pinned-older) = (%q, %q, %v), want (gen-pinned-v1, active, nil)", gotGen, gotStatus, err)
	}

	probeCandidates := []backfill.ScopeGenerationPartition{
		{ScopeID: "git-repository-scope:repo-argo-url", GenerationID: "gen-argo-url"},
		{ScopeID: "git-repository-scope:repo-argo-url", GenerationID: "gen-argo-url"},
		{ScopeID: "git-repository-scope:repo-argo-appset", GenerationID: "gen-argo-appset"},
		{ScopeID: "git-repository-scope:repo-argo-app", GenerationID: "gen-argo-app"},
		{ScopeID: "git-repository-scope:repo-argo-artifact", GenerationID: "gen-argo-artifact"},
		{ScopeID: "gcp:project:argo-gcp:relationship:global", GenerationID: "gen-argo-gcp"},
		{ScopeID: "git-repository-scope:repo-nonargo-empty", GenerationID: "gen-nonargo-empty"},
		{ScopeID: "git-repository-scope:repo-nonargo-scalar", GenerationID: "gen-nonargo-scalar"},
		{ScopeID: "git-repository-scope:repo-argo-superseded", GenerationID: "gen-argo-sup-v1"},
		{ScopeID: "git-repository-scope:repo-argo-superseded", GenerationID: "gen-argo-sup-v2"},
		{ScopeID: "git-repository-scope:repo-0001", GenerationID: "gen-repo-1-v2"},
	}
	scopeArr, genArr := make([]string, 0, len(probeCandidates)), make([]string, 0, len(probeCandidates))
	for _, p := range probeCandidates {
		scopeArr = append(scopeArr, p.ScopeID)
		genArr = append(genArr, p.GenerationID)
	}
	assertSymmetricExceptAllZero(t, ctx, database, "ListArgoCDBearingPartitionsQuery",
		backfill.ListArgoCDBearingPartitionsQuery, legacy11918ListArgoCDBearingPartitionsQuery,
		array.StringArray(scopeArr), array.StringArray(genArr))
	assertSymmetricExceptAllZero(t, ctx, database, "ListArgoCDBearingPartitionsQuery(empty)",
		backfill.ListArgoCDBearingPartitionsQuery, legacy11918ListArgoCDBearingPartitionsQuery,
		array.StringArray{}, array.StringArray{})
	_, _ = backfill.BackfillArgoCDManifestScopeIndex(ctx, sqlDB, 5000)
	bearing, err := backfill.LoadArgoCDBearingPartitions(ctx, sqlDB, probeCandidates)
	if err != nil {
		t.Fatalf("LoadArgoCDBearingPartitions: %v", err)
	}
	wantBearing := map[backfill.ScopeGenerationPartition]struct{}{
		{ScopeID: "git-repository-scope:repo-argo-url", GenerationID: "gen-argo-url"}:           {},
		{ScopeID: "git-repository-scope:repo-argo-appset", GenerationID: "gen-argo-appset"}:     {},
		{ScopeID: "git-repository-scope:repo-argo-app", GenerationID: "gen-argo-app"}:           {},
		{ScopeID: "git-repository-scope:repo-argo-artifact", GenerationID: "gen-argo-artifact"}: {},
		{ScopeID: "gcp:project:argo-gcp:relationship:global", GenerationID: "gen-argo-gcp"}:     {},
	}
	if !reflect.DeepEqual(bearing, wantBearing) {
		t.Fatalf("LoadArgoCDBearingPartitions mismatch:\ngot:  %v\nwant: %v", bearing, wantBearing)
	}

	// 2. EXPLAIN (ANALYZE, BUFFERS) under BOTH force_custom_plan AND force_generic_plan.
	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open dedicated conn: %v", err)
	}
	defer func() { _ = conn.Close() }()
	const probeArgsSQL = "ARRAY['git-repository-scope:repo-0001']::text[], ARRAY['gen-repo-1-v2']::text[]"
	assertPreparedPlans(t, ctx, conn, [][3]string{
		{"ListArgoCDBearingPartitionsQuery", backfill.ListArgoCDBearingPartitionsQuery, probeArgsSQL},
	}, checkArgoCDProbePlan)
	t.Logf("ActiveRepositoryGenerationsQuery plan:\n%s",
		explainBoundsShape(t, ctx, database, backfill.ActiveRepositoryGenerationsQuery))

	// 3. Live concurrency & contract proofs for publishDeferredBackfillPartition.
	t.Run("generation_advances_between_prelock_probe_and_lock", func(t *testing.T) {
		at := time.Date(2026, time.November, 3, 0, 0, 0, 0, time.UTC)
		const scopeID, genOld, genNew, repoID = "git-repository-scope:repo-adv-11918", "gen-adv-1", "gen-adv-2", "repo-adv-11918"
		seedLiveScopeGen(t, ctx, database, scopeID, "repository", genOld, "active", sql.NullString{String: genOld, Valid: true}, at)
		_, _ = backfill.BackfillArgoCDManifestScopeIndex(ctx, sqlDB, 10)

		store := newLiveBackfillStore(database)
		advanced := false
		store.DB = interceptExecQueryer{
			ExecQueryer: sqlDB,
			onQuery: func(query string, _ []any) {
				if query != backfill.LookupArgoCDManifestScopeIndexQuery || advanced {
					return
				}
				advanced = true
				if _, err := database.ExecContext(ctx, `UPDATE scope_generations SET status = 'superseded' WHERE generation_id = $1`, genOld); err != nil {
					t.Errorf("supersede old gen: %v", err)
				}
				if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ($1, $2, 'snapshot', $3::timestamptz + interval '1 minute', $3::timestamptz + interval '1 minute', 'active')`, genNew, scopeID, at); err != nil {
					t.Errorf("insert successor gen: %v", err)
				}
				if _, err := database.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`, genNew, scopeID); err != nil {
					t.Errorf("activate successor gen: %v", err)
				}
			},
		}

		published, err := store.PublishDeferredBackfillPartitions(ctx,
			map[backfill.ScopeGenerationPartition][]string{{ScopeID: scopeID, GenerationID: genOld}: {repoID}},
			nil, "fp-adv", 1, nil)
		if err != nil || published != 0 {
			t.Fatalf("PublishDeferredBackfillPartitions = (%d, %v), want (0, nil)", published, err)
		}
		if n := countRows(t, ctx, database, `SELECT count(*) FROM deferred_backfill_partition_memo WHERE scope_id = $1`, scopeID); n != 0 {
			t.Fatalf("memo rows = %d, want 0 for advanced generation", n)
		}
		if n := countRows(t, ctx, database, `SELECT count(*) FROM graph_projection_phase_state WHERE scope_id = $1`, scopeID); n != 0 {
			t.Fatalf("phase rows = %d, want 0 for advanced generation", n)
		}
	})

	t.Run("pending_generation_mutated_before_lock_withholds_stale_memo", func(t *testing.T) {
		at := time.Date(2026, time.November, 3, 1, 0, 0, 0, time.UTC)
		for _, tc := range []struct {
			name, scopeID, genID, repoID string
			mutateArgoCD, alsoActivate   bool
			wantMemos                    int
		}{
			{"pending_mutated_stays_pending", "git-repository-scope:repo-pend-1", "gen-pend-1", "repo-pend-1", true, false, 0},
			{"pending_mutated_then_activated", "git-repository-scope:repo-pend-2", "gen-pend-2", "repo-pend-2", true, true, 0},
			{"pending_clean_writes_memo", "git-repository-scope:repo-pend-3", "gen-pend-3", "repo-pend-3", false, false, 1},
		} {
			t.Run(tc.name, func(t *testing.T) {
				seedLiveScopeGen(t, ctx, database, tc.scopeID, "repository", tc.genID, "pending", sql.NullString{}, at)
				if err := backfill.UpsertArgoCDManifestScopeIndex(ctx, sqlDB, backfill.ArgoCDManifestScopeIndexEntry{ScopeID: tc.scopeID, GenerationID: tc.genID}, "", at); err != nil {
					t.Fatalf("seed index for pending %s: %v", tc.genID, err)
				}
				store := newLiveBackfillStore(database)
				if tc.mutateArgoCD {
					mutated := false
					store.Beginner = interceptBeginner{
						Beginner: sqlDB,
						onBegin: func() {
							if mutated {
								return
							}
							mutated = true
							if _, err := database.ExecContext(ctx, `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload) VALUES ($1, $2, $3, 'content', fact_domain_family('content'), $1, 'git', $1, $4, $4, '{"content":"apiVersion: argoproj.io/v1alpha1"}'::jsonb)`, "f-mut-"+tc.genID, tc.scopeID, tc.genID, at); err != nil {
								t.Errorf("mutate pending gen: %v", err)
							}
							if err := backfill.UpsertArgoCDManifestScopeIndex(ctx, sqlDB, backfill.ArgoCDManifestScopeIndexEntry{ScopeID: tc.scopeID, GenerationID: tc.genID, HasArgoCDManifest: true}, "", at); err != nil {
								t.Errorf("mutate pending gen index: %v", err)
							}
							if tc.alsoActivate {
								if _, err := database.ExecContext(ctx, `UPDATE scope_generations SET status = 'active' WHERE generation_id = $1`, tc.genID); err != nil {
									t.Errorf("activate pending gen: %v", err)
								}
								if _, err := database.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`, tc.genID, tc.scopeID); err != nil {
									t.Errorf("set active pointer: %v", err)
								}
							}
						},
					}
				}
				published, err := store.PublishDeferredBackfillPartitions(ctx,
					map[backfill.ScopeGenerationPartition][]string{{ScopeID: tc.scopeID, GenerationID: tc.genID}: {tc.repoID}},
					nil, "fp-pend", 1, nil)
				if err != nil || published != 1 {
					t.Fatalf("PublishDeferredBackfillPartitions = (%d, %v), want (1, nil)", published, err)
				}
				if got := countRows(t, ctx, database,
					`SELECT count(*) FROM deferred_backfill_partition_memo WHERE scope_id = $1 AND generation_id = $2`,
					tc.scopeID, tc.genID); got != tc.wantMemos {
					t.Fatalf("memo rows = %d, want %d", got, tc.wantMemos)
				}
			})
		}
	})

	t.Run("pre_lock_probe_holds_zero_advisory_locks", func(t *testing.T) {
		at := time.Date(2026, time.November, 3, 2, 0, 0, 0, time.UTC)
		const scopeID, genID, repoID = "git-repository-scope:repo-lock-free", "gen-lock-free", "repo-lock-free"
		seedLiveScopeGen(t, ctx, database, scopeID, "repository", genID, "active", sql.NullString{String: genID, Valid: true}, at)
		_, _ = backfill.BackfillArgoCDManifestScopeIndex(ctx, sqlDB, 10)

		probeEntered, releaseProbe := make(chan struct{}), make(chan struct{})
		released := false
		releaseOnce := func() {
			if !released {
				released = true
				close(releaseProbe)
			}
		}
		defer releaseOnce()

		var baseProbes, txProbes atomic.Int64
		store := newLiveBackfillStore(database)
		store.DB = interceptExecQueryer{
			ExecQueryer: sqlDB,
			onQuery: func(query string, _ []any) {
				if query == backfill.LookupArgoCDManifestScopeIndexQuery {
					baseProbes.Add(1)
					close(probeEntered)
					<-releaseProbe
				}
			},
		}
		store.Beginner = interceptBeginner{
			Beginner: sqlDB,
			onTxQ: func(query string) {
				if query == backfill.LookupArgoCDManifestScopeIndexQuery {
					txProbes.Add(1)
				}
			},
		}

		done := make(chan error, 1)
		var published int
		go func() {
			var pubErr error
			published, pubErr = store.PublishDeferredBackfillPartitions(ctx,
				map[backfill.ScopeGenerationPartition][]string{{ScopeID: scopeID, GenerationID: genID}: {repoID}},
				nil, "fp-lock-free", 1, nil)
			done <- pubErr
		}()

		select {
		case <-probeEntered:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for pre-lock ArgoCD probe to enter")
		}

		lockTx, err := database.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin concurrent shared-lock tx: %v", err)
		}
		defer func() { _ = lockTx.Rollback() }()
		if _, err := lockTx.ExecContext(ctx, `SET LOCAL lock_timeout = '500ms'`); err != nil {
			t.Fatalf("set lock_timeout: %v", err)
		}
		repoLockKey := lockstore.DeferredMaintenanceRepoLockKeyFromID(repoID)
		var acquired bool
		if err := lockTx.QueryRowContext(ctx,
			`SELECT pg_try_advisory_xact_lock_shared(hashtext($1), hashtext($2))`,
			lockstore.DeferredMaintenanceLockNamespace, repoLockKey).Scan(&acquired); err != nil {
			t.Fatalf("pg_try_advisory_xact_lock_shared: %v", err)
		}
		if !acquired {
			t.Fatal("concurrent pg_try_advisory_xact_lock_shared blocked during ArgoCD probe; exclusive lock is still held")
		}
		if _, err := lockTx.ExecContext(ctx,
			lockstore.DeferredMaintenancePartitionedSharedLockSQL,
			lockstore.DeferredMaintenanceLockNamespace, repoLockKey); err != nil {
			t.Fatalf("pg_advisory_xact_lock_shared blocked during ArgoCD probe: %v", err)
		}
		_ = lockTx.Rollback()
		releaseOnce()

		if err := <-done; err != nil || published != 1 {
			t.Fatalf("PublishDeferredBackfillPartitions = (%d, %v), want (1, nil)", published, err)
		}
		if baseProbes.Load() != 1 || txProbes.Load() != 0 {
			t.Fatalf("ArgoCD probes base=%d tx=%d, want base=1 tx=0", baseProbes.Load(), txProbes.Load())
		}
		if got := countRows(t, ctx, database,
			`SELECT count(*) FROM deferred_backfill_partition_memo WHERE scope_id = $1 AND generation_id = $2`,
			scopeID, genID); got != 1 {
			t.Fatalf("memo rows = %d, want 1", got)
		}
	})
}
