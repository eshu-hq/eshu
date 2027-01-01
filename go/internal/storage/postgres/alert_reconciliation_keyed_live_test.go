// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	factkeys "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/keys"

	"github.com/eshu-hq/eshu/go/internal/facts"
	securityalert "github.com/eshu-hq/eshu/go/internal/reducer/security/alert"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
)

// dsnForSecurityAlertKeyedProof returns the live Postgres DSN for the
// security-alert keyed-reader differential proof, or "" to skip it.
func dsnForSecurityAlertKeyedProof(t *testing.T) string {
	t.Helper()
	for _, key := range []string{
		"ESHU_SECURITY_ALERT_KEYED_PROOF_DSN",
		"ESHU_TEST_POSTGRES_DSN",
		"ESHU_POSTGRES_TEST_DSN",
		"ESHU_POSTGRES_DSN",
	} {
		if dsn := strings.TrimSpace(os.Getenv(key)); dsn != "" {
			return dsn
		}
	}
	return ""
}

// TestListActiveSecurityAlertReconciliationFactsKeyedEquivalentToLegacy is
// the live bidirectional differential proof for the keyed security-alert
// reader (issue #10875): with version-1-style sidecar rows written by the
// real writer and the backfill marker present, the keyed EXISTS query must
// return exactly the legacy six-arm query's set — no dropped facts, no
// paging-corrupting duplicates.
func TestListActiveSecurityAlertReconciliationFactsKeyedEquivalentToLegacy(t *testing.T) {
	dsn := dsnForSecurityAlertKeyedProof(t)
	if dsn == "" {
		t.Skip("set ESHU_SECURITY_ALERT_KEYED_PROOF_DSN to run the security-alert keyed-reader differential proof")
	}
	ctx := context.Background()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	schema := fmt.Sprintf("security_alert_keyed_proof_%d", time.Now().UnixNano())
	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create proof schema: %v", err)
	}
	t.Cleanup(func() { _, _ = db.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE") })
	if _, err := db.ExecContext(ctx, "SET search_path TO "+schema+", public"); err != nil {
		t.Fatalf("set search_path: %v", err)
	}
	execAll := func(statements ...string) {
		t.Helper()
		for _, statement := range statements {
			if _, err := db.ExecContext(ctx, statement); err != nil {
				t.Fatalf("proof ddl: %v\n%s", err, statement)
			}
		}
	}
	execAll(
		`CREATE TABLE ingestion_scopes (scope_id TEXT PRIMARY KEY, active_generation_id TEXT)`,
		`CREATE TABLE scope_generations (scope_id TEXT NOT NULL, generation_id TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'active', PRIMARY KEY (scope_id, generation_id))`,
		`CREATE TABLE fact_records (
    fact_id TEXT, scope_id TEXT NOT NULL, generation_id TEXT NOT NULL,
    fact_kind TEXT NOT NULL, stable_fact_key TEXT NOT NULL DEFAULT '',
    schema_version TEXT NOT NULL DEFAULT '0', collector_kind TEXT NOT NULL DEFAULT 'u',
    fencing_token BIGINT NOT NULL DEFAULT 0, source_confidence TEXT NOT NULL DEFAULT 'u',
    source_system TEXT NOT NULL DEFAULT 'git', source_fact_key TEXT NOT NULL DEFAULT '',
    source_uri TEXT NULL, source_record_id TEXT NULL, observed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    ingested_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    is_tombstone BOOLEAN NOT NULL DEFAULT FALSE, payload JSONB NOT NULL DEFAULT '{}'::jsonb,
    domain_family TEXT NOT NULL,
    PRIMARY KEY (domain_family, fact_id)
) PARTITION BY LIST (domain_family)`,
		`CREATE TABLE fact_records_code PARTITION OF fact_records FOR VALUES IN ('code')`,
		`CREATE TABLE fact_records_documentation PARTITION OF fact_records FOR VALUES IN ('documentation')`,
		`CREATE TABLE fact_records_cloud_infra PARTITION OF fact_records FOR VALUES IN ('cloud_infra')`,
		`CREATE TABLE fact_records_identity_secrets PARTITION OF fact_records FOR VALUES IN ('identity_secrets')`,
		`CREATE TABLE fact_records_kubernetes_runtime PARTITION OF fact_records FOR VALUES IN ('kubernetes_runtime')`,
		`CREATE TABLE fact_records_supply_chain PARTITION OF fact_records FOR VALUES IN ('supply_chain')`,
		`CREATE TABLE fact_records_operations PARTITION OF fact_records FOR VALUES IN ('operations')`,
		`CREATE TABLE fact_records_reducer_derived PARTITION OF fact_records FOR VALUES IN ('reducer_derived')`,
		`CREATE TABLE security_alert_reconciliation_keys (
    fact_id TEXT NOT NULL, scope_id TEXT NOT NULL, generation_id TEXT NOT NULL,
    key_kind TEXT NOT NULL, key_value TEXT NOT NULL,
    PRIMARY KEY (fact_id, key_kind, key_value)
)`,
		`CREATE TABLE security_alert_reconciliation_key_backfill_markers (marker_name TEXT PRIMARY KEY, completed_at TIMESTAMPTZ NOT NULL DEFAULT NOW())`,
		`CREATE TABLE relationship_reference_candidate_keys (
    fact_id TEXT NOT NULL, scope_id TEXT NOT NULL, generation_id TEXT NOT NULL,
    fact_kind TEXT NOT NULL DEFAULT '', keys_version INTEGER NOT NULL DEFAULT 3,
    PRIMARY KEY (fact_id)
)`,
		`INSERT INTO ingestion_scopes (scope_id, active_generation_id) VALUES ('scope-1', 'gen-1')`,
		`INSERT INTO scope_generations (scope_id, generation_id, status) VALUES ('scope-1', 'gen-1', 'active')`,
	)

	seed := func(factID, kind string, tombstone bool, payload string) {
		t.Helper()
		family, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			t.Fatalf("DomainFamilyForFactKind(%q): %v", kind, err)
		}
		if _, err := db.ExecContext(ctx,
			`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, observed_at, is_tombstone, payload)
VALUES ($1, 'scope-1', 'gen-1', $2, $3, NOW(), $4, $5::jsonb)`,
			factID, kind, family, tombstone, payload); err != nil {
			t.Fatalf("seed fact %q: %v", factID, err)
		}
	}
	// Matched by repository arm (verbatim, padded value stored but matched on exact).
	seed("fact-repo", "security_alert.repository_alert", false, `{"repository_id": "acme/app"}`)
	// Matched by package arm + scalar cve arm.
	seed("fact-pkg", "reducer_package_consumption_correlation", false, `{"package_id": "pkg:npm/left-pad", "cve_id": "CVE-2024-0001"}`)
	// Matched by cve_ids array arm + advisory arm (scalar + array union).
	seed("fact-vuln", "security_alert.repository_alert", false, `{"cve_ids": ["CVE-2024-0002"], "ghsa_ids": ["GHSA-1"], "advisory_id": "GHSA-2"}`)
	// Object-shaped cve_ids: ?| matches key names; must survive the conversion.
	seed("fact-obj", "security_alert.repository_alert", false, `{"cve_ids": {"CVE-2024-0003": {}}}`)
	// Non-string array element: ?| never matches it under either form.
	seed("fact-num-arr", "security_alert.repository_alert", false, `{"cve_ids": [20240002]}`)
	// Retired impact kind (#11200): excluded by both legacy and keyed fact statements.
	seed("fact-impact-retired", "reducer_supply_chain_impact_finding", false, `{"cve_id": "CVE-2024-0001"}`)
	// Noise: eligible kind but no matching identifier.
	seed("fact-noise", "security_alert.repository_alert", false, `{"repository_id": "someone/else"}`)
	// Wrong kind: identifiers present but the load never reads it.
	seed("fact-kind", "content", false, `{"repository_id": "acme/app"}`)
	// Tombstone with identifiers: excluded by both forms.
	seed("fact-tomb", "security_alert.repository_alert", true, `{"repository_id": "acme/app"}`)
	// Numeric scalar id: the legacy arm reads payload->>'repository_id',
	// which renders the JSON number as text, so the "12345" filter matches.
	seed("fact-num-repo", "security_alert.repository_alert", false, `{"repository_id": 12345}`)
	// Boolean scalar id: ->> renders true as text, so the "true" filter matches.
	seed("fact-bool-pkg", "reducer_package_consumption_correlation", false, `{"package_id": true}`)
	// Numeric scalar cve id: ->> renders the JSON number as text.
	seed("fact-num-cve", "security_alert.repository_alert", false, `{"cve_id": 20240001}`)

	envelopes := []facts.Envelope{
		{FactID: "fact-repo", ScopeID: "scope-1", GenerationID: "gen-1", FactKind: "security_alert.repository_alert", Payload: map[string]any{"repository_id": "acme/app"}},
		{FactID: "fact-pkg", ScopeID: "scope-1", GenerationID: "gen-1", FactKind: "reducer_package_consumption_correlation", Payload: map[string]any{"package_id": "pkg:npm/left-pad", "cve_id": "CVE-2024-0001"}},
		{FactID: "fact-vuln", ScopeID: "scope-1", GenerationID: "gen-1", FactKind: "security_alert.repository_alert", Payload: map[string]any{"cve_ids": []any{"CVE-2024-0002"}, "ghsa_ids": []any{"GHSA-1"}, "advisory_id": "GHSA-2"}},
		{FactID: "fact-obj", ScopeID: "scope-1", GenerationID: "gen-1", FactKind: "security_alert.repository_alert", Payload: map[string]any{"cve_ids": map[string]any{"CVE-2024-0003": map[string]any{}}}},
		{FactID: "fact-impact-retired", ScopeID: "scope-1", GenerationID: "gen-1", FactKind: "reducer_supply_chain_impact_finding", Payload: map[string]any{"cve_id": "CVE-2024-0001"}},
		{FactID: "fact-noise", ScopeID: "scope-1", GenerationID: "gen-1", FactKind: "security_alert.repository_alert", Payload: map[string]any{"repository_id": "someone/else"}},
		{FactID: "fact-kind", ScopeID: "scope-1", GenerationID: "gen-1", FactKind: "content", Payload: map[string]any{"repository_id": "acme/app"}},
		{FactID: "fact-tomb", ScopeID: "scope-1", GenerationID: "gen-1", FactKind: "security_alert.repository_alert", IsTombstone: true, Payload: map[string]any{"repository_id": "acme/app"}},
		{FactID: "fact-num-repo", ScopeID: "scope-1", GenerationID: "gen-1", FactKind: "security_alert.repository_alert", Payload: map[string]any{"repository_id": float64(12345)}},
		{FactID: "fact-bool-pkg", ScopeID: "scope-1", GenerationID: "gen-1", FactKind: "reducer_package_consumption_correlation", Payload: map[string]any{"package_id": true}},
		{FactID: "fact-num-cve", ScopeID: "scope-1", GenerationID: "gen-1", FactKind: "security_alert.repository_alert", Payload: map[string]any{"cve_id": float64(20240001)}},
		{FactID: "fact-num-arr", ScopeID: "scope-1", GenerationID: "gen-1", FactKind: "security_alert.repository_alert", Payload: map[string]any{"cve_ids": []any{float64(20240002)}}},
	}
	if err := refreshSecurityAlertReconciliationKeys(ctx, SQLDB{DB: db}, envelopes); err != nil {
		t.Fatalf("seed security alert keys with the production writer: %v", err)
	}

	filter := securityalert.SecurityAlertReconciliationFactFilter{
		RepositoryIDs: []string{"acme/app", "12345"},
		PackageIDs:    []string{"pkg:npm/left-pad", "true"},
		CVEIDs:        []string{"CVE-2024-0001", "CVE-2024-0002", "CVE-2024-0003", "20240001"},
		GHSAIDs:       []string{"GHSA-1", "GHSA-2"},
	}
	load := func(query string) []string {
		t.Helper()
		rows, err := db.QueryContext(ctx, query,
			array.StringArray(filter.RepositoryIDs), array.StringArray(filter.PackageIDs),
			array.StringArray(filter.CVEIDs), array.StringArray(filter.GHSAIDs),
			"", pgshared.ListFactsByKindPageSize)
		if err != nil {
			t.Fatalf("query: %v", err)
		}
		defer func() { _ = rows.Close() }()
		var ids []string
		for rows.Next() {
			var id string
			cols := make([]any, 16)
			cols[0] = &id
			for i := 1; i < 16; i++ {
				var v any
				cols[i] = &v
			}
			if err := rows.Scan(cols...); err != nil {
				t.Fatalf("scan: %v", err)
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("rows: %v", err)
		}
		sort.Strings(ids)
		return ids
	}
	legacy := load(listActiveSecurityAlertReconciliationFactsQuery)
	keyed := load(listActiveSecurityAlertReconciliationFactsKeyedQuery)
	want := []string{"fact-bool-pkg", "fact-num-cve", "fact-num-repo", "fact-obj", "fact-pkg", "fact-repo", "fact-vuln"}
	if fmt.Sprint(legacy) != fmt.Sprint(want) {
		t.Fatalf("legacy set = %v, want %v", legacy, want)
	}
	if fmt.Sprint(keyed) != fmt.Sprint(legacy) {
		t.Fatalf("keyed set = %v diverges from legacy set = %v", keyed, legacy)
	}

	t.Run("retired_key_backfill_convergence_guard", func(t *testing.T) {
		// Every identifier-bearing seeded fact above carries keys from the
		// real writer; fact-num-arr derives zero keys by design and must not
		// flag. relationship_reference_candidate_keys is empty, so neither
		// sidecar is unconverged.
		got, err := factkeys.CheckRetiredKeyBackfillConvergence(ctx, statusstore.SQLQueryer{DB: db})
		if err != nil || got.AlertReconciliationUnconverged || got.RelationshipReferenceUnconverged {
			t.Fatalf("converged DB = (%+v, %v), want false/false nil", got, err)
		}

		// Plant an unkeyed identifier-bearing alert fact without the retired
		// v1 marker: guard must report AlertReconciliationUnconverged.
		seed("fact-unkeyed-guard", "security_alert.repository_alert", false, `{"repository_id": "repo-unkeyed"}`)
		got, err = factkeys.CheckRetiredKeyBackfillConvergence(ctx, statusstore.SQLQueryer{DB: db})
		if err != nil || !got.AlertReconciliationUnconverged || got.RelationshipReferenceUnconverged {
			t.Fatalf("unkeyed alert without v1 marker = (%+v, %v), want true/false nil", got, err)
		}

		// Seeding the retired v1 marker short-circuits the alert check.
		if _, err := db.ExecContext(ctx, `
INSERT INTO security_alert_reconciliation_key_backfill_markers (marker_name, completed_at)
VALUES ($1, now())`, factkeys.RetiredSecurityAlertKeyBackfillMarkerName); err != nil {
			t.Fatalf("seed v1 alert marker: %v", err)
		}
		got, err = factkeys.CheckRetiredKeyBackfillConvergence(ctx, statusstore.SQLQueryer{DB: db})
		if err != nil || got.AlertReconciliationUnconverged || got.RelationshipReferenceUnconverged {
			t.Fatalf("v1 marker present = (%+v, %v), want false/false nil", got, err)
		}

		// Planting a keys_version < 3 row triggers RelationshipReferenceUnconverged.
		if _, err := db.ExecContext(ctx, `
INSERT INTO relationship_reference_candidate_keys (
    scope_id, generation_id, fact_id, fact_kind, keys_version
) VALUES ('scope-a', 'gen-a', 'fact-unkeyed-guard', 'code.file', 2)`); err != nil {
			t.Fatalf("insert pre-v3 relref row: %v", err)
		}
		got, err = factkeys.CheckRetiredKeyBackfillConvergence(ctx, statusstore.SQLQueryer{DB: db})
		if err != nil || got.AlertReconciliationUnconverged || !got.RelationshipReferenceUnconverged {
			t.Fatalf("pre-v3 relref row = (%+v, %v), want false/true nil", got, err)
		}
	})
}

// TestListActiveSecurityAlertReconciliationFactsKeyedPlanDrivesFromLookupIndexLive
// proves on live PostgreSQL 18 that listActiveSecurityAlertReconciliationFactsKeyedQuery
// drives from security_alert_reconciliation_keys_lookup_idx (no correlated
// SubPlan EXISTS scans and no full active-scope scan of
// fact_records_scope_generation_idx) in both custom and force_generic_plan
// modes, while preserving exact multi-page parity with the legacy query (#12901).
func TestListActiveSecurityAlertReconciliationFactsKeyedPlanDrivesFromLookupIndexLive(t *testing.T) {
	dsn := dsnForSecurityAlertKeyedProof(t)
	if dsn == "" {
		t.Skip("set ESHU_SECURITY_ALERT_KEYED_PROOF_DSN or ESHU_TEST_POSTGRES_DSN to run the keyed-reader EXPLAIN proof")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	schema := fmt.Sprintf("security_alert_keyed_plan_%d", time.Now().UnixNano())
	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create plan schema: %v", err)
	}
	t.Cleanup(func() { _, _ = db.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE") })
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire pinned connection: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := conn.ExecContext(ctx, "SET search_path TO "+schema+", public"); err != nil {
		t.Fatalf("set search_path: %v", err)
	}
	for _, stmt := range []string{
		`CREATE TABLE ingestion_scopes (scope_id TEXT PRIMARY KEY, collector_kind TEXT NOT NULL DEFAULT 'git', active_generation_id TEXT)`,
		`CREATE TABLE scope_generations (scope_id TEXT NOT NULL, generation_id TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'active', PRIMARY KEY (scope_id, generation_id))`,
		`CREATE TABLE fact_records (
    fact_id TEXT, scope_id TEXT NOT NULL, generation_id TEXT NOT NULL,
    fact_kind TEXT NOT NULL, stable_fact_key TEXT NOT NULL DEFAULT '',
    schema_version TEXT NOT NULL DEFAULT '1.0.0', collector_kind TEXT NOT NULL DEFAULT 'git',
    fencing_token BIGINT NOT NULL DEFAULT 0, source_confidence TEXT NOT NULL DEFAULT 'observed',
    source_system TEXT NOT NULL DEFAULT 'git', source_fact_key TEXT NOT NULL DEFAULT '',
    source_uri TEXT NULL, source_record_id TEXT NULL, observed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    ingested_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    is_tombstone BOOLEAN NOT NULL DEFAULT FALSE, payload JSONB NOT NULL DEFAULT '{}'::jsonb,
    domain_family TEXT NOT NULL,
    PRIMARY KEY (domain_family, fact_id)
) PARTITION BY LIST (domain_family)`,
		`CREATE TABLE fact_records_code PARTITION OF fact_records FOR VALUES IN ('code')`,
		`CREATE TABLE fact_records_documentation PARTITION OF fact_records FOR VALUES IN ('documentation')`,
		`CREATE TABLE fact_records_cloud_infra PARTITION OF fact_records FOR VALUES IN ('cloud_infra')`,
		`CREATE TABLE fact_records_identity_secrets PARTITION OF fact_records FOR VALUES IN ('identity_secrets')`,
		`CREATE TABLE fact_records_kubernetes_runtime PARTITION OF fact_records FOR VALUES IN ('kubernetes_runtime')`,
		`CREATE TABLE fact_records_supply_chain PARTITION OF fact_records FOR VALUES IN ('supply_chain')`,
		`CREATE TABLE fact_records_operations PARTITION OF fact_records FOR VALUES IN ('operations')`,
		`CREATE TABLE fact_records_reducer_derived PARTITION OF fact_records FOR VALUES IN ('reducer_derived')`,
		`CREATE INDEX fact_records_scope_generation_idx ON fact_records (scope_id, generation_id, fact_kind, observed_at DESC)`,
		`CREATE INDEX fact_records_scope_generation_keyset_idx ON fact_records (scope_id, generation_id, observed_at, fact_id)`,
		`CREATE TABLE security_alert_reconciliation_keys (
    fact_id TEXT NOT NULL, scope_id TEXT NOT NULL, generation_id TEXT NOT NULL,
    key_kind TEXT NOT NULL, key_value TEXT NOT NULL,
    PRIMARY KEY (fact_id, key_kind, key_value)
)`,
		`CREATE INDEX security_alert_reconciliation_keys_partition_idx ON security_alert_reconciliation_keys (scope_id, generation_id, fact_id)`,
		`CREATE INDEX security_alert_reconciliation_keys_lookup_idx ON security_alert_reconciliation_keys (key_kind, key_value, scope_id, generation_id, fact_id)`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("create plan fixture ddl: %v\n%s", err, stmt)
		}
	}

	seedTx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin seed tx: %v", err)
	}
	defer func() { _ = seedTx.Rollback() }()
	if _, err := seedTx.ExecContext(ctx, `SET LOCAL synchronous_commit = on`); err != nil {
		t.Fatalf("set synchronous_commit: %v", err)
	}
	for _, stmt := range []string{
		`INSERT INTO ingestion_scopes (scope_id, active_generation_id)
		 SELECT 'scope-' || g, 'gen-' || g FROM generate_series(1, 500) AS g`,
		`INSERT INTO scope_generations (scope_id, generation_id, status)
		 SELECT scope_id, active_generation_id, 'active' FROM ingestion_scopes`,
		`INSERT INTO scope_generations (scope_id, generation_id, status)
		 VALUES ('scope-1', 'gen-superseded', 'superseded')`,
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, payload)
		 SELECT 'noise-' || lpad(g::text, 6, '0'), 'scope-' || (1 + (g % 500)), 'gen-' || (1 + (g % 500)),
		        'file', 'code', jsonb_build_object('padding', repeat('x', 120))
		 FROM generate_series(1, 10000) AS g`,
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, payload)
		 SELECT 'alert-' || lpad(g::text, 5, '0'), 'scope-' || (1 + (g % 250)), 'gen-' || (1 + (g % 250)),
		        'security_alert.repository_alert', 'supply_chain',
		        jsonb_build_object('repository_id', 'acme/repo-' || (g % 50), 'cve_id', 'CVE-2026-' || g)
		 FROM generate_series(1, 500) AS g`,
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, payload) VALUES
		 ('alert-multi', 'scope-1', 'gen-1', 'security_alert.repository_alert', 'supply_chain', '{"repository_id":"acme/repo-1","package_id":"pkg:npm/hot","cve_ids":["CVE-2026-1","CVE-2026-2"],"ghsa_ids":["GHSA-hot-1"]}'),
		 ('alert-tomb', 'scope-1', 'gen-1', 'security_alert.repository_alert', 'supply_chain', '{"repository_id":"acme/repo-1"}'),
		 ('alert-old-gen', 'scope-1', 'gen-superseded', 'security_alert.repository_alert', 'supply_chain', '{"repository_id":"acme/repo-1"}')`,
		`UPDATE fact_records SET is_tombstone = TRUE WHERE fact_id = 'alert-tomb'`,
		`INSERT INTO security_alert_reconciliation_keys (fact_id, scope_id, generation_id, key_kind, key_value)
		 SELECT fact_id, scope_id, generation_id, 'repository', payload->>'repository_id'
		 FROM fact_records WHERE fact_kind = 'security_alert.repository_alert' AND payload ? 'repository_id'
		 UNION ALL
		 SELECT fact_id, scope_id, generation_id, 'cve', payload->>'cve_id'
		 FROM fact_records WHERE fact_kind = 'security_alert.repository_alert' AND payload ? 'cve_id'`,
		`INSERT INTO security_alert_reconciliation_keys (fact_id, scope_id, generation_id, key_kind, key_value) VALUES
		 ('alert-multi', 'scope-1', 'gen-1', 'package', 'pkg:npm/hot'),
		 ('alert-multi', 'scope-1', 'gen-1', 'cve', 'CVE-2026-1'),
		 ('alert-multi', 'scope-1', 'gen-1', 'cve', 'CVE-2026-2'),
		 ('alert-multi', 'scope-1', 'gen-1', 'advisory', 'GHSA-hot-1')
		 ON CONFLICT DO NOTHING`,
	} {
		if _, err := seedTx.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed plan fixture: %v\n%s", err, stmt)
		}
	}
	if err := seedTx.Commit(); err != nil {
		t.Fatalf("commit seed tx: %v", err)
	}
	for _, table := range []string{"ingestion_scopes", "scope_generations", "fact_records", "security_alert_reconciliation_keys"} {
		if _, err := conn.ExecContext(ctx, "VACUUM ANALYZE "+table); err != nil {
			t.Fatalf("vacuum analyze %s: %v", table, err)
		}
	}

	// Verify multi-page cursor parity and dedup (page size 3) against legacy.
	drainIDs := func(query string, repos, pkgs, cves, ghsas []string, pageSize int) []string {
		t.Helper()
		var all []string
		cursor := ""
		for {
			rows, err := conn.QueryContext(ctx, query,
				array.StringArray(repos), array.StringArray(pkgs),
				array.StringArray(cves), array.StringArray(ghsas),
				cursor, pageSize)
			if err != nil {
				t.Fatalf("query page (cursor=%q): %v", cursor, err)
			}
			var page []string
			for rows.Next() {
				var id string
				cols := make([]any, 16)
				cols[0] = &id
				for i := 1; i < 16; i++ {
					var v any
					cols[i] = &v
				}
				if err := rows.Scan(cols...); err != nil {
					_ = rows.Close()
					t.Fatalf("scan: %v", err)
				}
				page = append(page, id)
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				t.Fatalf("rows err: %v", err)
			}
			_ = rows.Close()
			all = append(all, page...)
			if len(page) < pageSize {
				break
			}
			cursor = page[len(page)-1]
		}
		return all
	}
	repos := []string{"acme/repo-1"}
	pkgs := []string{"pkg:npm/hot"}
	cves := []string{"CVE-2026-1", "CVE-2026-42"}
	ghsas := []string{"GHSA-hot-1"}
	legacyIDs := drainIDs(listActiveSecurityAlertReconciliationFactsQuery, repos, pkgs, cves, ghsas, 3)
	keyedIDs := drainIDs(listActiveSecurityAlertReconciliationFactsKeyedQuery, repos, pkgs, cves, ghsas, 3)
	if len(legacyIDs) != 12 {
		t.Fatalf("legacy matched %d rows (%v), want 12 (10 repo-1 alerts + CVE-2026-42 + alert-multi)", len(legacyIDs), legacyIDs)
	}
	if fmt.Sprint(keyedIDs) != fmt.Sprint(legacyIDs) {
		t.Fatalf("paged keyed IDs = %v, want exact legacy order %v", keyedIDs, legacyIDs)
	}
	// Empty subset arrays (package-only) must match legacy too.
	if got, want := drainIDs(listActiveSecurityAlertReconciliationFactsKeyedQuery, nil, pkgs, nil, nil, 10),
		drainIDs(listActiveSecurityAlertReconciliationFactsQuery, nil, pkgs, nil, nil, 10); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("package-only keyed IDs = %v, want %v", got, want)
	}

	assertKeyedPlan := func(mode string) string {
		t.Helper()
		tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatalf("begin explain tx (%s): %v", mode, err)
		}
		defer func() { _ = tx.Rollback() }()
		if mode != "" {
			if _, err := tx.ExecContext(ctx, "SET LOCAL plan_cache_mode = "+mode); err != nil {
				t.Fatalf("set plan_cache_mode=%s: %v", mode, err)
			}
		}
		var planJSON string
		if mode == "force_generic_plan" {
			if _, err := tx.ExecContext(ctx,
				"PREPARE eshu_alert_keyed_plan (text[], text[], text[], text[], text, integer) AS "+listActiveSecurityAlertReconciliationFactsKeyedQuery,
			); err != nil {
				t.Fatalf("PREPARE (%s): %v", mode, err)
			}
			defer func() { _, _ = tx.ExecContext(ctx, "DEALLOCATE eshu_alert_keyed_plan") }()
			execStmt := "EXECUTE eshu_alert_keyed_plan (ARRAY['acme/repo-1']::text[], ARRAY['pkg:npm/hot']::text[], ARRAY['CVE-2026-1','CVE-2026-42']::text[], ARRAY['GHSA-hot-1']::text[], '', 500)"
			if err := tx.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+execStmt).Scan(&planJSON); err != nil {
				t.Fatalf("EXPLAIN EXECUTE (%s): %v", mode, err)
			}
			if !strings.Contains(planJSON, "$1") {
				t.Fatalf("keyed query (%s) did not produce a generic plan (missing $1 parameter):\n%s", mode, planJSON)
			}
		} else if err := tx.QueryRowContext(ctx,
			"EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+listActiveSecurityAlertReconciliationFactsKeyedQuery,
			array.StringArray(repos), array.StringArray(pkgs),
			array.StringArray(cves), array.StringArray(ghsas),
			"", 500,
		).Scan(&planJSON); err != nil {
			t.Fatalf("EXPLAIN (%s): %v", mode, err)
		}
		if strings.Contains(planJSON, `"Parent Relationship": "SubPlan"`) {
			t.Fatalf("keyed query (%s) contains correlated SubPlan:\n%s", mode, planJSON)
		}
		nodes := flattenExplainPlanNodes(t, planJSON)
		var sawLookupIdx, sawFactPkey bool
		for _, node := range nodes {
			if node.IndexName == "security_alert_reconciliation_keys_lookup_idx" {
				sawLookupIdx = true
			}
			if node.IndexName == "fact_records_pkey" ||
				node.IndexName == "fact_records_supply_chain_pkey" ||
				node.IndexName == "fact_records_reducer_derived_pkey" {
				sawFactPkey = true
			} else if strings.HasPrefix(node.IndexName, "fact_records_") && strings.HasSuffix(node.IndexName, "_pkey") {
				t.Fatalf("keyed query (%s) probed pruned sibling partition index %s:\n%s", mode, node.IndexName, planJSON)
			}
			// Post-522 the parent-attached globals render only through
			// their auto children (fact_records_<family>_
			// scope_id_generation_id_...), so the child stem rides
			// beside the parent names.
			if node.IndexName == "fact_records_scope_generation_idx" ||
				node.IndexName == "fact_records_scope_generation_keyset_idx" ||
				strings.Contains(node.IndexName, "_scope_id_generation_id_") ||
				node.IndexName == "security_alert_reconciliation_keys_partition_idx" {
				t.Fatalf("keyed query (%s) scanned forbidden index %s:\n%s", mode, node.IndexName, planJSON)
			}
			if node.NodeType != "Seq Scan" {
				continue
			}
			// security_alert_reconciliation_keys is unpartitioned: any
			// sequential scan is a fallback, regardless of row count.
			if node.RelationName == "security_alert_reconciliation_keys" {
				t.Fatalf("keyed query (%s) used Seq Scan on %s:\n%s", mode, node.RelationName, planJSON)
			}
			// A fact_records leaf scan is excused only as an empty
			// unpruned sibling-leaf probe: zero actual rows AND zero
			// Rows Removed by Filter AND zero shared buffer hits/reads.
			if strings.HasPrefix(node.RelationName, "fact_records") &&
				(node.ActualRows > 0 || node.RowsRemovedFilter > 0 || node.SharedHitBlocks+node.SharedReadBlocks > 0) {
				t.Fatalf("keyed query (%s) used Seq Scan on %s (rows=%.2f removed=%.0f hit=%.0f read=%.0f):\n%s",
					mode, node.RelationName, node.ActualRows, node.RowsRemovedFilter, node.SharedHitBlocks, node.SharedReadBlocks, planJSON)
			}
		}
		if !sawLookupIdx {
			t.Fatalf("keyed query (%s) did not drive from security_alert_reconciliation_keys_lookup_idx:\n%s", mode, planJSON)
		}
		if !sawFactPkey {
			t.Fatalf("keyed query (%s) did not probe fact_records_pkey:\n%s", mode, planJSON)
		}
		t.Logf("listActiveSecurityAlertReconciliationFactsKeyedQuery (%s): %s", mode, planJSON)
		return planJSON
	}
	autoPlanJSON := assertKeyedPlan("auto")
	_ = assertKeyedPlan("force_generic_plan")
	// Before/after measurement on the same seeded PG18 corpus: verbatim pre-#12901 OR-EXISTS query vs UNION-keyed.
	const legacyOrExistsQuery = `SELECT fact.fact_id, fact.scope_id, fact.generation_id, fact.fact_kind, fact.stable_fact_key, fact.schema_version, fact.collector_kind, fact.fencing_token, fact.source_confidence, fact.source_system, fact.source_fact_key, COALESCE(fact.source_uri, ''), COALESCE(fact.source_record_id, ''), fact.observed_at, fact.is_tombstone, fact.payload FROM fact_records AS fact JOIN ingestion_scopes AS scope ON scope.scope_id = fact.scope_id AND scope.active_generation_id = fact.generation_id JOIN scope_generations AS generation ON generation.scope_id = fact.scope_id AND generation.generation_id = fact.generation_id WHERE fact.fact_kind IN ('security_alert.repository_alert', 'reducer_package_consumption_correlation') AND fact.is_tombstone = FALSE AND generation.status = 'active' AND (EXISTS (SELECT 1 FROM security_alert_reconciliation_keys AS keys WHERE keys.fact_id = fact.fact_id AND keys.scope_id = fact.scope_id AND keys.generation_id = fact.generation_id AND keys.key_kind = 'repository' AND keys.key_value = ANY($1::text[])) OR EXISTS (SELECT 1 FROM security_alert_reconciliation_keys AS keys WHERE keys.fact_id = fact.fact_id AND keys.scope_id = fact.scope_id AND keys.generation_id = fact.generation_id AND keys.key_kind = 'package' AND keys.key_value = ANY($2::text[])) OR EXISTS (SELECT 1 FROM security_alert_reconciliation_keys AS keys WHERE keys.fact_id = fact.fact_id AND keys.scope_id = fact.scope_id AND keys.generation_id = fact.generation_id AND keys.key_kind = 'cve' AND keys.key_value = ANY($3::text[])) OR EXISTS (SELECT 1 FROM security_alert_reconciliation_keys AS keys WHERE keys.fact_id = fact.fact_id AND keys.scope_id = fact.scope_id AND keys.generation_id = fact.generation_id AND keys.key_kind = 'advisory' AND keys.key_value = ANY($4::text[]))) AND ($5 = '' OR fact.fact_id > $5) ORDER BY fact.fact_id ASC LIMIT $6`
	var legacyPlanJSON string
	if err := conn.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+legacyOrExistsQuery,
		array.StringArray(repos), array.StringArray(pkgs), array.StringArray(cves), array.StringArray(ghsas), "", 500,
	).Scan(&legacyPlanJSON); err != nil {
		t.Fatalf("EXPLAIN legacy OR-EXISTS: %v", err)
	}
	legacyBlocks, _, legacyMS := explainAnalyzeBuffersMetrics(t, legacyPlanJSON)
	keyedBlocks, _, keyedMS := explainAnalyzeBuffersMetrics(t, autoPlanJSON)
	t.Logf("alert_reconciliation_keyed BEFORE (OR-EXISTS): blocks=%d exec=%.2fms | AFTER (keyed UNION): blocks=%d exec=%.2fms",
		legacyBlocks, legacyMS, keyedBlocks, keyedMS)
	if keyedBlocks*5 >= legacyBlocks {
		t.Fatalf("keyed UNION buffers (%d) did not cut legacy OR-EXISTS buffers (%d) by >5x", keyedBlocks, legacyBlocks)
	}
}

func explainAnalyzeBuffersMetrics(t *testing.T, raw string) (totalBlocks, factBlocks int64, execMS float64) {
	t.Helper()
	type bufNode struct {
		RelationName string    `json:"Relation Name"`
		SharedHit    int64     `json:"Shared Hit Blocks"`
		SharedRead   int64     `json:"Shared Read Blocks"`
		Plans        []bufNode `json:"Plans"`
	}
	var top []struct {
		ExecutionTime float64 `json:"Execution Time"`
		Plan          bufNode `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(raw), &top); err != nil || len(top) == 0 {
		t.Fatalf("decode EXPLAIN buffers JSON: err=%v len=%d\n%s", err, len(top), raw)
	}
	var walk func(n bufNode)
	walk = func(n bufNode) {
		if n.RelationName == "fact_records" || strings.HasPrefix(n.RelationName, "fact_records_") {
			factBlocks += n.SharedHit + n.SharedRead
		}
		for _, child := range n.Plans {
			walk(child)
		}
	}
	walk(top[0].Plan)
	return top[0].Plan.SharedHit + top[0].Plan.SharedRead, factBlocks, top[0].ExecutionTime
}

type explainPlanNode struct {
	NodeType          string            `json:"Node Type"`
	RelationName      string            `json:"Relation Name"`
	IndexName         string            `json:"Index Name"`
	ActualRows        float64           `json:"Actual Rows"`
	RowsRemovedFilter float64           `json:"Rows Removed by Filter"`
	SharedHitBlocks   float64           `json:"Shared Hit Blocks"`
	SharedReadBlocks  float64           `json:"Shared Read Blocks"`
	Plans             []explainPlanNode `json:"Plans"`
}

func flattenExplainPlanNodes(t *testing.T, raw string) []explainPlanNode {
	t.Helper()
	var top []struct {
		Plan explainPlanNode `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(raw), &top); err != nil {
		t.Fatalf("decode EXPLAIN JSON: %v\n%s", err, raw)
	}
	var out []explainPlanNode
	var walk func(n explainPlanNode)
	walk = func(n explainPlanNode) {
		out = append(out, n)
		for _, child := range n.Plans {
			walk(child)
		}
	}
	for _, item := range top {
		walk(item.Plan)
	}
	return out
}
