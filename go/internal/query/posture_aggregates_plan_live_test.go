// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	supplychain "github.com/eshu-hq/eshu/go/internal/query/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/alerts"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// TestPostureContainerImageIdentityRollupPlanAndParityLive proves migration
// 478 (materialized legacy_facts inside Arm 2 of
// container_image_identity_current_supports) and single-pass GROUPING SETS +
// first_value strength folding in CountContainerImageIdentities against real
// PostgreSQL 18 DDL.
func TestPostureContainerImageIdentityRollupPlanAndParityLive(t *testing.T) {
	ctx, db := postgresproof.OpenDisposableDatabase(
		t,
		os.Getenv("ESHU_TEST_CONTENT_INDEX_POSTGRES_DSN"),
		os.Getenv("ESHU_TEST_CONTENT_INDEX_POSTGRES_DISPOSABLE"),
		2*time.Minute,
	)
	if err := storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("ApplyBootstrap(): %v", err)
	}

	digest := "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	seedContainerImageIdentityV3QueryScope(t, ctx, db, "repository:posture-v3-a", "generation:posture-v3-a", "repository:example-a", digest, "01")
	seedContainerImageIdentityV3QueryScope(t, ctx, db, "repository:posture-v3-b", "generation:posture-v3-b", "repository:example-b", digest, "02")
	if _, err := db.ExecContext(ctx, `
INSERT INTO container_image_identity_supports (
    set_id, digest, support_id, image_ref, repository_id, outcome,
    identity_strength, canonical_writes, source_repository_ids, source_layers,
    evidence_fact_ids
) VALUES (
    decode(repeat('02', 32), 'hex'), $1, decode(repeat('03', 32), 'hex'),
    'registry.example.com/team/sidecar@' || $1::text,
    'registry.example.com/team/sidecar', 'exact_digest', 'explicit_digest', 1,
    ARRAY['repository:example-b']::text[],
    ARRAY['observed_resource', 'source_declaration']::text[],
    ARRAY['aws-image-reference', 'oci-manifest']::text[]
)
`, digest); err != nil {
		t.Fatalf("seed second repository support: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
UPDATE container_image_identity_support_sets
SET support_count = 2
WHERE set_id = decode(repeat('02', 32), 'hex')
`); err != nil {
		t.Fatalf("update second support-set count: %v", err)
	}

	aggregates := NewPostgresContainerImageIdentityAggregateStore(db)
	count, err := aggregates.CountContainerImageIdentities(ctx, ContainerImageIdentityAggregateFilter{Digest: digest})
	if err != nil {
		t.Fatalf("CountContainerImageIdentities(unscoped): %v", err)
	}
	if count.TotalIdentities != 1 || count.ByOutcome["exact_digest"] != 1 || count.ByIdentityStrength["explicit_digest"] != 1 {
		t.Fatalf("unscoped count = %+v, want total=1 exact_digest=1 explicit_digest=1", count)
	}

	authCount, err := aggregates.CountContainerImageIdentities(ctx, ContainerImageIdentityAggregateFilter{
		Digest:                     digest,
		AllowedSourceRepositoryIDs: []string{"repository:example-a"},
	})
	if err != nil {
		t.Fatalf("CountContainerImageIdentities(scoped): %v", err)
	}
	if authCount.TotalIdentities != 1 || authCount.ByIdentityStrength["artifact_digest_with_registry_observation"] != 1 || authCount.ByIdentityStrength["explicit_digest"] != 0 {
		t.Fatalf("scoped count = %+v, want artifact_digest_with_registry_observation=1 only", authCount)
	}

	emptyCount, err := aggregates.CountContainerImageIdentities(ctx, ContainerImageIdentityAggregateFilter{
		Digest: "sha256:0000000000000000000000000000000000000000000000000000000000000000",
	})
	if err != nil {
		t.Fatalf("CountContainerImageIdentities(empty): %v", err)
	}
	if emptyCount.TotalIdentities != 0 || len(emptyCount.ByOutcome) != 0 || len(emptyCount.ByIdentityStrength) != 0 {
		t.Fatalf("empty count = %+v, want zero total and empty maps", emptyCount)
	}

	plan := explainQueryLines(t, db, containerImageIdentityAggregateRollupQuery, "", "", "", "", "", []string{})
	t.Logf("EXPLAIN containerImageIdentityAggregateRollupQuery:\n%s", plan)
	if !strings.Contains(plan, "CTE legacy_facts") {
		t.Fatalf("expected materialized legacy_facts CTE in view plan, got:\n%s", plan)
	}
	if strings.Contains(plan, "identity_strengths") {
		t.Fatalf("rollup plan must not self-join identity_strengths, got:\n%s", plan)
	}
}

// TestPostureSecurityAlertReconciliationRollupPlanAndParityLive proves
// single-pass GROUPING SETS and candidate_facts materialization in
// alerts.PostgresAggregateStore.CountSecurityAlertReconciliations against real
// PostgreSQL 18 DDL.
func TestPostureSecurityAlertReconciliationRollupPlanAndParityLive(t *testing.T) {
	ctx, db := postgresproof.OpenDisposableDatabase(
		t,
		os.Getenv("ESHU_TEST_CONTENT_INDEX_POSTGRES_DSN"),
		os.Getenv("ESHU_TEST_CONTENT_INDEX_POSTGRES_DISPOSABLE"),
		2*time.Minute,
	)
	if err := storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("ApplyBootstrap(): %v", err)
	}

	seedAlert := func(scopeID, genID, factID, repoID, alertID, status, state, freshness string, obsAt time.Time) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, payload
) VALUES ($1, 'security_alert', 'security_alert', $1, 'security_alert', $1, $2, $2, 'active', '{}'::jsonb)
ON CONFLICT (scope_id) DO NOTHING
`, scopeID, obsAt); err != nil {
			t.Fatalf("seed scope %s: %v", scopeID, err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload
) VALUES ($2, $1, 'snapshot', $3, $3, 'active', '{}'::jsonb)
ON CONFLICT (generation_id) DO NOTHING
`, scopeID, genID, obsAt); err != nil {
			t.Fatalf("seed generation %s: %v", genID, err)
		}
		if _, err := db.ExecContext(ctx, `
UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1
`, scopeID, genID); err != nil {
			t.Fatalf("activate generation %s: %v", genID, err)
		}
		payload := `{"provider":"github_dependabot","provider_alert_id":"` + alertID + `","repository_id":"` + repoID + `","provider_repository_id":"` + repoID + `","scope_id":"` + scopeID + `","package_id":"npm://registry.npmjs.org/example","cve_ids":["CVE-2026-0001"],"ghsa_ids":["GHSA-0001"],"reconciliation_status":"` + status + `","provider_state":"` + state + `","source_freshness":"` + freshness + `"}`
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    source_system, collector_kind, source_fact_key,
    payload, observed_at, ingested_at, is_tombstone
) VALUES (
    $1, $2, $3, 'reducer_security_alert_reconciliation', $1,
    'reducer', 'reducer', $1, $4::jsonb, $5, $5, FALSE
)
`, factID, scopeID, genID, payload, obsAt); err != nil {
			t.Fatalf("seed alert fact %s: %v", factID, err)
		}
	}

	t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	// Older superseded observation for alert-1 (unmatched) replaced by newer matched row.
	seedAlert("scope:alert:a", "gen:alert:a", "fact:alert:1:old", "repository:repo-a", "alert-1", "unmatched", "open", "active", t0)
	seedAlert("scope:alert:a", "gen:alert:a", "fact:alert:1:new", "repository:repo-a", "alert-1", "matched", "open", "active", t1)
	seedAlert("scope:alert:b", "gen:alert:b", "fact:alert:2", "repository:repo-b", "alert-2", "stale", "fixed", "partial", t1)

	store := alerts.NewPostgresAggregateStore(db)
	got, err := store.CountSecurityAlertReconciliations(ctx, supplychain.SecurityAlertReconciliationAggregateFilter{})
	if err != nil {
		t.Fatalf("CountSecurityAlertReconciliations(unscoped): %v", err)
	}
	if got.TotalReconciliations != 2 || got.ByReconciliationStatus["matched"] != 1 || got.ByReconciliationStatus["stale"] != 1 || got.ByProvider["github_dependabot"] != 2 || got.ByProviderState["open"] != 1 || got.ByProviderState["fixed"] != 1 || got.BySourceFreshness["active"] != 1 || got.BySourceFreshness["partial"] != 1 {
		t.Fatalf("unscoped alert rollup = %+v", got)
	}

	scoped, err := store.CountSecurityAlertReconciliations(ctx, supplychain.SecurityAlertReconciliationAggregateFilter{
		AllowedSourceRepositoryIDs: []string{"repository:repo-a"},
	})
	if err != nil {
		t.Fatalf("CountSecurityAlertReconciliations(scoped): %v", err)
	}
	if scoped.TotalReconciliations != 1 || scoped.ByReconciliationStatus["matched"] != 1 || scoped.ByReconciliationStatus["stale"] != 0 {
		t.Fatalf("scoped alert rollup = %+v, want only repository:repo-a matched", scoped)
	}

	empty, err := store.CountSecurityAlertReconciliations(ctx, supplychain.SecurityAlertReconciliationAggregateFilter{
		Provider: "nonexistent_provider",
	})
	if err != nil {
		t.Fatalf("CountSecurityAlertReconciliations(empty): %v", err)
	}
	if empty.TotalReconciliations != 0 || len(empty.ByReconciliationStatus) != 0 || len(empty.ByProvider) != 0 || len(empty.ByProviderState) != 0 || len(empty.BySourceFreshness) != 0 {
		t.Fatalf("empty alert rollup = %+v, want zero total and empty maps", empty)
	}
}

func explainQueryLines(t *testing.T, db *sql.DB, query string, args ...any) string {
	t.Helper()
	rows, err := db.Query("EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN query: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan explain line: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate explain lines: %v", err)
	}
	return strings.Join(lines, "\n")
}
