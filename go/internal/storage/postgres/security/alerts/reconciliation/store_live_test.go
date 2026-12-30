// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reconciliation_test

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/security/alerts/reconciliation"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func openAlertReconciliationProofDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_SECURITY_ALERT_RECONCILIATION_STORE_PROOF_DSN"))
	optIn := strings.TrimSpace(os.Getenv("ESHU_SECURITY_ALERT_RECONCILIATION_STORE_PROOF_DISPOSABLE"))
	if dsn != "" {
		var err error
		dsn, err = postgresproof.WithDatabase(dsn, "postgres")
		if err != nil {
			t.Fatalf("retarget alert reconciliation proof DSN to postgres: %v", err)
		}
	}
	template := postgresproof.OpenBootstrapTemplate(t, dsn, optIn, 5*time.Minute,
		postgresproof.FlavourPublicBootstrap,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		})
	return postgresproof.OpenBootstrapTemplateClone(t, dsn, optIn, 5*time.Minute, template)
}

func seedAlertScopeGenLive(ctx context.Context, t *testing.T, db *sql.DB, scopeID, genID, activeGen string, now time.Time) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
    observed_at, ingested_at, status, active_generation_id, payload
) VALUES ($1, 'security_alert', 'github_dependabot', $1, 'security_alert', $1, $2, $2, 'active', NULLIF($3, ''), '{}'::jsonb)
ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = NULLIF($3, ''), status = 'active'`,
		scopeID, now, activeGen); err != nil {
		t.Fatalf("seed scope %s: %v", scopeID, err)
	}
	if _, err := db.ExecContext(ctx, `
UPDATE scope_generations SET status = 'superseded'
WHERE scope_id = $1 AND generation_id <> $2 AND status = 'active'`,
		scopeID, genID); err != nil {
		t.Fatalf("supersede prior generations for %s: %v", scopeID, err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
VALUES ($1, $2, 'sync', $3, $3, $3, 'active', '{}'::jsonb)
ON CONFLICT (generation_id) DO UPDATE SET status = 'active'`,
		genID, scopeID, now); err != nil {
		t.Fatalf("seed generation %s: %v", genID, err)
	}
}

func countAlertRowsForScopeGen(ctx context.Context, t *testing.T, db *sql.DB, scopeID, genID string) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM security_alert_reconciliations_current
WHERE scope_id = $1 AND generation_id = $2`, scopeID, genID).Scan(&n); err != nil {
		t.Fatalf("count rows (%s, %s): %v", scopeID, genID, err)
	}
	return n
}

func sampleAlertRow(scopeID, genID, factID, alertNum string, now time.Time) reconciliation.Row {
	return reconciliation.Row{
		ScopeID:                 scopeID,
		GenerationID:            genID,
		FactID:                  factID,
		Provider:                "github_dependabot",
		ProviderAlertID:         "alert-" + alertNum,
		ProviderAlertNumber:     alertNum,
		ProviderRepositoryID:    "security-alert:github:acme/api",
		PayloadScopeID:          scopeID,
		RepositoryID:            "repository:r_acme_api",
		PackageID:               "npm:lodash",
		ProviderState:           "open",
		ReconciliationStatus:    "matched",
		SourceFreshness:         "active",
		CollectionCoverageState: "complete",
		CVEIDs:                  []string{"CVE-2026-1001", "CVE-2026-1002"},
		GHSAIDs:                 []string{"GHSA-aaaa-bbbb-cccc"},
		ObservedAt:              now,
		IngestedAt:              now,
	}
}

// TestAlertReconciliationStoreLiveUpsertFlipSupersededAndConcurrentPartitions
// proves the shipped 18-array UNNEST upsert, JSON-encoded string array to
// TEXT[] write-path decoding, timestamptz round-trip, scope advisory lock,
// concurrent sibling-partition preservation, active-generation flip pruning,
// and late superseded retry skip directly against live PostgreSQL.
func TestAlertReconciliationStoreLiveUpsertFlipSupersededAndConcurrentPartitions(t *testing.T) {
	ctx, sqlDB := openAlertReconciliationProofDB(t)
	store := reconciliation.NewStore(postgres.SQLDB{DB: sqlDB})
	now := time.Date(2026, 12, 30, 2, 0, 0, 0, time.UTC)
	scopeID := "security-alert:github:acme"

	// 1. Seed gen-1 as active and write two concurrent sibling partitions of gen-1.
	seedAlertScopeGenLive(ctx, t, sqlDB, scopeID, "gen-1", "gen-1", now)

	partA := []reconciliation.Row{
		sampleAlertRow(scopeID, "gen-1", "fact:a1", "1", now),
		sampleAlertRow(scopeID, "gen-1", "fact:a2", "2", now),
	}
	partB := []reconciliation.Row{
		sampleAlertRow(scopeID, "gen-1", "fact:b1", "3", now),
		sampleAlertRow(scopeID, "gen-1", "fact:b2", "4", now),
	}

	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for _, batch := range [][]reconciliation.Row{partA, partB, partA, partB} {
		batch := batch
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := store.UpsertGenerationRows(ctx, batch); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent UpsertRows() error = %v", err)
	}
	if got := countAlertRowsForScopeGen(ctx, t, sqlDB, scopeID, "gen-1"); got != 4 {
		t.Fatalf("gen-1 row count after concurrent sibling partitions = %d, want 4", got)
	}

	// Verify TEXT[] CVE/GHSA decoding and timestamptz round-trip on live Postgres.
	var cveHit bool
	var gotObservedAt, gotIngestedAt time.Time
	if err := sqlDB.QueryRowContext(ctx, `
SELECT 'CVE-2026-1002' = ANY(cve_ids) AND 'GHSA-aaaa-bbbb-cccc' = ANY(ghsa_ids),
       observed_at, ingested_at
FROM security_alert_reconciliations_current
WHERE scope_id = $1 AND generation_id = 'gen-1' AND fact_id = 'fact:a1'`, scopeID).Scan(&cveHit, &gotObservedAt, &gotIngestedAt); err != nil {
		t.Fatalf("verify array and timestamp columns: %v", err)
	}
	if !cveHit {
		t.Fatal("expected cve_ids and ghsa_ids TEXT[] arrays to contain decoded advisory IDs")
	}
	if !gotObservedAt.UTC().Equal(now) || !gotIngestedAt.UTC().Equal(now) {
		t.Fatalf("timestamps = (%v, %v), want (%v, %v)", gotObservedAt.UTC(), gotIngestedAt.UTC(), now, now)
	}

	// 2. Flip active_generation_id to gen-2 and upsert gen-2: gen-1 must prune.
	seedAlertScopeGenLive(ctx, t, sqlDB, scopeID, "gen-2", "gen-2", now.Add(time.Minute))
	res, err := store.UpsertGenerationRows(ctx, []reconciliation.Row{
		sampleAlertRow(scopeID, "gen-2", "fact:g2-1", "10", now.Add(time.Minute)),
	})
	if err != nil {
		t.Fatalf("UpsertGenerationRows(gen-2) error = %v", err)
	}
	if res.Upserted != 1 || res.PrunedSuperseded != 4 || res.SupersededScopes != 0 {
		t.Fatalf("UpsertGenerationRows(gen-2) result = %+v, want upserted=1 pruned=4 superseded=0", res)
	}
	if got := countAlertRowsForScopeGen(ctx, t, sqlDB, scopeID, "gen-1"); got != 0 {
		t.Fatalf("gen-1 rows after active flip to gen-2 = %d, want 0 (pruned)", got)
	}
	if got := countAlertRowsForScopeGen(ctx, t, sqlDB, scopeID, "gen-2"); got != 1 {
		t.Fatalf("gen-2 rows = %d, want 1", got)
	}

	// 3. Late retry of superseded gen-1 must be skipped whole without inserting gen-1 or disturbing gen-2.
	lateRes, err := store.UpsertGenerationRows(ctx, []reconciliation.Row{
		sampleAlertRow(scopeID, "gen-1", "fact:stale", "99", now),
	})
	if err != nil {
		t.Fatalf("UpsertGenerationRows(late gen-1) error = %v", err)
	}
	if lateRes.Upserted != 0 || lateRes.SupersededScopes != 1 {
		t.Fatalf("UpsertGenerationRows(late gen-1) result = %+v, want upserted=0 superseded=1", lateRes)
	}
	if got := countAlertRowsForScopeGen(ctx, t, sqlDB, scopeID, "gen-1"); got != 0 {
		t.Fatalf("late superseded gen-1 resurrected %d rows, want 0", got)
	}
	if got := countAlertRowsForScopeGen(ctx, t, sqlDB, scopeID, "gen-2"); got != 1 {
		t.Fatalf("gen-2 rows after late gen-1 retry = %d, want 1", got)
	}

	// 4. Empty-generation PruneSupersededGenerations on gen-3 removes gen-2 cleanly.
	seedAlertScopeGenLive(ctx, t, sqlDB, scopeID, "gen-3", "gen-3", now.Add(2*time.Minute))
	pruned, err := store.PruneSupersededGenerations(ctx, scopeID, "gen-3")
	if err != nil {
		t.Fatalf("PruneSupersededGenerations(gen-3) error = %v", err)
	}
	if pruned != 1 {
		t.Fatalf("PruneSupersededGenerations(gen-3) pruned = %d, want 1", pruned)
	}
	if got := countAlertRowsForScopeGen(ctx, t, sqlDB, scopeID, "gen-2"); got != 0 {
		t.Fatalf("gen-2 rows after PruneSupersededGenerations(gen-3) = %d, want 0", got)
	}

	// 5. Cascade delete when scope is removed.
	if _, err := store.UpsertGenerationRows(ctx, []reconciliation.Row{
		sampleAlertRow(scopeID, "gen-3", "fact:g3-1", "11", now.Add(2*time.Minute)),
	}); err != nil {
		t.Fatalf("UpsertGenerationRows(gen-3) error = %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `DELETE FROM ingestion_scopes WHERE scope_id = $1`, scopeID); err != nil {
		t.Fatalf("delete scope %s: %v", scopeID, err)
	}
	if got := countAlertRowsForScopeGen(ctx, t, sqlDB, scopeID, "gen-3"); got != 0 {
		t.Fatalf("rows remaining after ON DELETE CASCADE = %d, want 0", got)
	}

	// 6. Prove migration 006 backfills pre-004 active security_alert facts
	// idempotently without overwriting existing read-model rows or pulling in
	// superseded, tombstoned, or non-security_alert rows.
	backfillScope := "security-alert:github:org:backfill-live"
	seedAlertScopeGenLive(ctx, t, sqlDB, backfillScope, "gen-old", "gen-old", now)
	seedAlertScopeGenLive(ctx, t, sqlDB, backfillScope, "gen-cur", "gen-cur", now.Add(time.Minute))
	if _, err := sqlDB.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
    observed_at, ingested_at, status, active_generation_id, payload
) VALUES ('repo:non-alert', 'repository', 'git', 'repo:non-alert', 'git', 'repo:non-alert', $1, $1, 'active', 'gen-repo', '{}'::jsonb)`, now); err != nil {
		t.Fatalf("seed non-alert scope: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
VALUES ('gen-repo', 'repo:non-alert', 'sync', $1, $1, $1, 'active', '{}'::jsonb)`, now); err != nil {
		t.Fatalf("seed non-alert generation: %v", err)
	}
	insertFact := func(factID, sID, gID string, tombstone bool, payload string) {
		t.Helper()
		if _, err := sqlDB.ExecContext(ctx, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
    source_fact_key, source_confidence, is_tombstone, observed_at, ingested_at,
    payload, domain_family
) VALUES (
    $1, $2, $3, 'reducer_security_alert_reconciliation', $1, 'github_dependabot',
    $1, 'inferred', $4, $5, $5, $6::jsonb, 'reducer_derived'
)`, factID, sID, gID, tombstone, now, payload); err != nil {
			t.Fatalf("seed fact %s: %v", factID, err)
		}
	}
	// Pre-existing materialized row in gen-cur (must survive ON CONFLICT DO NOTHING).
	if _, err := store.UpsertGenerationRows(ctx, []reconciliation.Row{
		sampleAlertRow(backfillScope, "gen-cur", "fact:already", "1", now),
	}); err != nil {
		t.Fatalf("seed already-materialized row: %v", err)
	}
	insertFact("fact:already", backfillScope, "gen-cur", false, `{"provider":"github_dependabot","provider_alert_id":"1","provider_alert_number":1,"repository_id":"repo:acme/other","package_id":"npm:other","provider_state":"dismissed","reconciliation_status":"dismissed","cve_ids":["CVE-2099-0001"],"ghsa_ids":[]}`)
	// Missing active fact that 006 must backfill with trimmed/unique-sorted arrays.
	insertFact("fact:missing", backfillScope, "gen-cur", false, `{"provider":" github_dependabot ","provider_alert_id":"2","provider_alert_number":2,"provider_repository_id":"security-alert:github:acme/app","repository_id":" repo:acme/app ","package_id":"npm:lodash","provider_state":"open","reconciliation_status":"matched","source_freshness":"active","collection_coverage_state":"complete","cve_ids":[" CVE-2026-2 ","CVE-2026-1","CVE-2026-2",""],"ghsa_ids":["GHSA-2","GHSA-1","GHSA-2"]}`)
	// Excluded rows: superseded generation, tombstone, and non-security_alert scope.
	insertFact("fact:superseded", backfillScope, "gen-old", false, `{"provider":"github_dependabot","provider_alert_id":"3","reconciliation_status":"matched"}`)
	insertFact("fact:tombstone", backfillScope, "gen-cur", true, `{"provider":"github_dependabot","provider_alert_id":"4","reconciliation_status":"matched"}`)
	insertFact("fact:non-alert", "repo:non-alert", "gen-repo", false, `{"provider":"github_dependabot","provider_alert_id":"5","reconciliation_status":"matched"}`)

	var backfillSQL string
	for _, def := range migrations.BootstrapDefinitions() {
		if strings.HasSuffix(def.Path, "006_security_alert_reconciliations_current_backfill.sql") {
			backfillSQL = def.SQL
			break
		}
	}
	if backfillSQL == "" {
		t.Fatal("006 backfill migration SQL not found")
	}
	// Run twice to prove ON CONFLICT DO NOTHING idempotency.
	for attempt := 1; attempt <= 2; attempt++ {
		if _, err := sqlDB.ExecContext(ctx, backfillSQL); err != nil {
			t.Fatalf("execute 006 backfill attempt %d: %v", attempt, err)
		}
	}
	if got := countAlertRowsForScopeGen(ctx, t, sqlDB, backfillScope, "gen-cur"); got != 2 {
		t.Fatalf("backfilled gen-cur rows = %d, want 2 (already + missing, no tombstone)", got)
	}
	if got := countAlertRowsForScopeGen(ctx, t, sqlDB, backfillScope, "gen-old"); got != 0 {
		t.Fatalf("backfilled superseded gen-old rows = %d, want 0", got)
	}
	if got := countAlertRowsForScopeGen(ctx, t, sqlDB, "repo:non-alert", "gen-repo"); got != 0 {
		t.Fatalf("backfilled non-security_alert scope rows = %d, want 0", got)
	}
	var gotStatus, gotProvider, gotRepo string
	var gotCVEsOK, gotGHSAsOK bool
	if err := sqlDB.QueryRowContext(ctx, `
SELECT reconciliation_status FROM security_alert_reconciliations_current
WHERE scope_id = $1 AND generation_id = 'gen-cur' AND fact_id = 'fact:already'`, backfillScope).Scan(&gotStatus); err != nil {
		t.Fatalf("read preserved row: %v", err)
	}
	if gotStatus != "matched" {
		t.Fatalf("already-materialized row status = %q, want preserved \"matched\"", gotStatus)
	}
	if err := sqlDB.QueryRowContext(ctx, `
SELECT provider, repository_id,
       cve_ids = ARRAY['CVE-2026-1','CVE-2026-2']::text[],
       ghsa_ids = ARRAY['GHSA-1','GHSA-2']::text[]
FROM security_alert_reconciliations_current
WHERE scope_id = $1 AND generation_id = 'gen-cur' AND fact_id = 'fact:missing'`, backfillScope).Scan(&gotProvider, &gotRepo, &gotCVEsOK, &gotGHSAsOK); err != nil {
		t.Fatalf("read backfilled row: %v", err)
	}
	if gotProvider != "github_dependabot" || gotRepo != "repo:acme/app" || !gotCVEsOK || !gotGHSAsOK {
		t.Fatalf("backfilled row = (provider=%q repo=%q cves=%v ghsas=%v), want trimmed + unique-sorted", gotProvider, gotRepo, gotCVEsOK, gotGHSAsOK)
	}
}
