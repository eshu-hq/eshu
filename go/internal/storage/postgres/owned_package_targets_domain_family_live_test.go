// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #13121 Slice 4 PostgreSQL 18.7 proof that the owned-package slot and resolver reads prune to fact_records_code via (domain_family = 'code' OR NULL) with index scans and zero non-code leaves, with pre-524 NULL-row parity; folded-index eligibility stays pinned by the hermetic conjunct guard; isolated bootstrap schema
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// ownedPackageNonCodeLeaves are the seven fact_records LIST leaves the
// owned-package reads must never touch once pruned by domain_family.
var ownedPackageNonCodeLeaves = []string{
	"fact_records_cloud_infra",
	"fact_records_documentation",
	"fact_records_identity_secrets",
	"fact_records_kubernetes_runtime",
	"fact_records_operations",
	"fact_records_reducer_derived",
	"fact_records_supply_chain",
}

// assertOwnedPackageDomainFamilyPruneLive proves Slice 4 of #13121 on live
// PostgreSQL 18.7 against the post-524 partitioned schema: the clock and
// slot-progress slot statements plus the by-name resolver touch only
// fact_records_code (zero scans of the other seven leaves, no Seq Scan on any
// fact leaf). No arm pins an index name, matching the #10007 EXPLAIN proof in
// the parent test: on this fixture the planner serves every arm from the
// scope-driven repo index (migration 121), and the same choice with the
// predicate neutralized to TRUE proves the preference is predicate-independent
// planner costing, not a Slice 4 regression. That the pruning predicate keeps
// every scan eligible for the folded entity index (migration 247) is pinned
// hermetically by TestOwnedPackageTargetsDomainFamilyKeepsFoldedIndexPredicates,
// and the folded seek itself is proven live for the manifest probe (which the
// resolver's folded expression is sliced from) by the manifest parity test.
// It then proves pre-524 NULL-domain_family rows read identically on a
// hand-built unpartitioned schema.
func assertOwnedPackageDomainFamilyPruneLive(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, collector_kind,
     source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT 'pad-code-' || n, 'scope-slot', 'gen-slot', 'content_entity', 'dep:pad:' || n, 'git',
    'git', 'pad-code-' || n, '2026-11-01T10:01:00Z'::timestamptz, now(), FALSE,
    jsonb_build_object('repo_id', 'scope-slot', 'relative_path', 'pad/package.json', 'entity_type', 'Variable',
      'entity_name', 'pad-pkg-' || lpad(n::text, 4, '0'),
      'entity_metadata', jsonb_build_object('config_kind', 'dependency', 'package_manager', 'npm', 'value', '1.0.0', 'lockfile', 'true')),
    fact_domain_family('content_entity')
FROM generate_series(1, 400) AS n
UNION ALL
SELECT 'pad-vuln-' || n, 'scope-slot', 'gen-slot', 'vulnerability.cve', 'cve:pad:' || n, 'osv',
    'osv', 'pad-vuln-' || n, '2026-11-01T10:01:00Z'::timestamptz, now(), FALSE,
    jsonb_build_object('cve_id', 'CVE-2026-' || lpad(n::text, 4, '0')),
    fact_domain_family('vulnerability.cve')
FROM generate_series(1, 200) AS n
UNION ALL
SELECT 'pad-other-' || fam.idx || '-' || i, 'scope-slot', 'gen-slot', fam.kind, 'other:pad:' || fam.idx || ':' || i, 'git',
    'git', 'pad-other-' || fam.idx || '-' || i, '2026-11-01T10:01:00Z'::timestamptz, now(), FALSE,
    jsonb_build_object('marker', fam.kind, 'seq', i),
    fact_domain_family(fam.kind)
FROM (VALUES
    (1, 'documentation_document'), (2, 'aws_resource'), (3, 'aws_iam_principal'),
    (4, 'kubernetes_live.service'), (5, 'incident.record'), (6, 'reducer_cloud_resource_identity')
) AS fam(idx, kind)
CROSS JOIN generate_series(1, 20) AS i;
ANALYZE ingestion_scopes; ANALYZE scope_generations; ANALYZE fact_records;
`); err != nil {
		t.Fatalf("seed partition-prune padding fixture: %v", err)
	}

	pms := ownedPackageManagerFilterValues([]string{"npm", "maven"}, true, true)
	parts, err := ownedResolverPartsOnce()
	if err != nil {
		t.Fatalf("ownedResolverPartsOnce: %v", err)
	}
	explain := func(label, query string, args ...any) {
		t.Helper()
		rows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
		if err != nil {
			t.Fatalf("EXPLAIN %s: %v", label, err)
		}
		defer func() { _ = rows.Close() }()
		var lines []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("scan EXPLAIN %s: %v", label, err)
			}
			lines = append(lines, line)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("rows EXPLAIN %s: %v", label, err)
		}
		plan := strings.Join(lines, "\n")
		t.Logf("EXPLAIN (%s):\n%s", label, plan)
		if !strings.Contains(plan, "fact_records_code") {
			t.Fatalf("%s never scanned fact_records_code:\n%s", label, plan)
		}
		for _, leaf := range ownedPackageNonCodeLeaves {
			if strings.Contains(plan, leaf) {
				t.Fatalf("%s failed partition pruning (touched %s):\n%s", label, leaf, plan)
			}
		}
		if strings.Contains(plan, "Seq Scan on fact_records") {
			t.Fatalf("%s fell back to Seq Scan on a fact_records leaf:\n%s", label, plan)
		}
	}
	explain("clock slot", listOwnedPackageDependencyTargetsQuery(true, true), pms, 50, int64(0), 50)
	explain("slot-progress", listOwnedPackageDependencySlotProgressQuery(true, true),
		pms, 50, int64(0), 50, int64(workflow.OwnedPackageVirtualSlotCount),
		"osv-prune-13121", workflow.SlotDerivationKindVulnerability, int64(0))
	explain("resolver by-name", ownedResolverByNameQuery(parts), pms,
		[]string{"pad-pkg-0001", "pad-pkg-0042", "pkg-0000"})

	assertOwnedPackageNullDomainFamilyParityLive(t, ctx, db)
}

// assertOwnedPackageNullDomainFamilyParityLive proves the OR-NULL arm keeps
// pre-524 rows: on a hand-built unpartitioned schema (domain_family NULL-able,
// as before migration 524) holding two NULL and one populated dependency row,
// the shipped clock statement returns exactly the rows the unpruned statement
// returns, while the strict domain_family = 'code' spelling drops the NULL
// rows. The strict comparison is the sensitivity check: it must see only the
// populated row, so a test that could not tell NULL handling apart cannot go
// green.
func assertOwnedPackageNullDomainFamilyParityLive(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("dedicated NULL-parity connection: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, `
CREATE SCHEMA owned_null_13121;
CREATE TABLE owned_null_13121.ingestion_scopes (scope_id TEXT PRIMARY KEY, active_generation_id TEXT);
CREATE TABLE owned_null_13121.scope_generations (scope_id TEXT, generation_id TEXT, status TEXT);
CREATE TABLE owned_null_13121.fact_records (
    fact_id TEXT PRIMARY KEY, scope_id TEXT, generation_id TEXT, fact_kind TEXT,
    domain_family TEXT NULL, source_system TEXT, is_tombstone BOOLEAN,
    payload JSONB, observed_at TIMESTAMPTZ);
INSERT INTO owned_null_13121.ingestion_scopes (scope_id, active_generation_id)
VALUES ('null-scope', 'null-gen');
INSERT INTO owned_null_13121.scope_generations (scope_id, generation_id, status)
VALUES ('null-gen-scope', 'null-gen', 'active'), ('null-scope', 'null-gen', 'active');
INSERT INTO owned_null_13121.fact_records
    (fact_id, scope_id, generation_id, fact_kind, domain_family, source_system, is_tombstone, payload, observed_at)
VALUES
    ('null-dep-1', 'null-scope', 'null-gen', 'content_entity', NULL, 'git', FALSE,
     jsonb_build_object('repo_id', 'null-scope', 'relative_path', 'package.json', 'entity_type', 'Variable', 'entity_name', 'null-pkg-a',
       'entity_metadata', jsonb_build_object('config_kind', 'dependency', 'package_manager', 'npm', 'value', '1.0.0', 'lockfile', 'true')), now()),
    ('null-dep-2', 'null-scope', 'null-gen', 'content_entity', NULL, 'git', FALSE,
     jsonb_build_object('repo_id', 'null-scope', 'relative_path', 'package.json', 'entity_type', 'Variable', 'entity_name', 'null-pkg-b',
       'entity_metadata', jsonb_build_object('config_kind', 'dependency', 'package_manager', 'npm', 'value', '2.0.0', 'lockfile', 'true')), now()),
    ('code-dep-3', 'null-scope', 'null-gen', 'content_entity', 'code', 'git', FALSE,
     jsonb_build_object('repo_id', 'null-scope', 'relative_path', 'package.json', 'entity_type', 'Variable', 'entity_name', 'null-pkg-c',
       'entity_metadata', jsonb_build_object('config_kind', 'dependency', 'package_manager', 'npm', 'value', '3.0.0', 'lockfile', 'true')), now()),
    ('null-tombstone', 'null-scope', 'null-gen', 'content_entity', NULL, 'git', TRUE,
     jsonb_build_object('repo_id', 'null-scope', 'relative_path', 'package.json', 'entity_type', 'Variable', 'entity_name', 'null-pkg-dead',
       'entity_metadata', jsonb_build_object('config_kind', 'dependency', 'package_manager', 'npm', 'value', '9.9.9', 'lockfile', 'true')), now()),
    ('null-nondep', 'null-scope', 'null-gen', 'content_entity', NULL, 'git', FALSE,
     jsonb_build_object('repo_id', 'null-scope', 'relative_path', 'src/index.ts', 'entity_type', 'Variable', 'entity_name', 'someVariable',
       'entity_metadata', jsonb_build_object('config_kind', 'other', 'package_manager', 'npm')), now());
SET search_path = owned_null_13121, public;
`); err != nil {
		t.Fatalf("seed unpartitioned NULL-parity schema: %v", err)
	}

	const prune = "(fact.domain_family = 'code' OR fact.domain_family IS NULL)"
	shipped := listOwnedPackageDependencyTargetsQuery(true, true)
	if !strings.Contains(shipped, prune) {
		t.Fatalf("shipped clock statement lost its pruning predicate")
	}
	unpruned := strings.Replace(shipped, prune, "TRUE", 1)
	strict := strings.Replace(shipped, prune, "fact.domain_family = 'code'", 1)
	pms := ownedPackageManagerFilterValues([]string{"npm"}, true, false)

	runIDs := func(label, query string) []string {
		t.Helper()
		rows, err := conn.QueryContext(ctx, query, pms, 50, int64(0), 0)
		if err != nil {
			t.Fatalf("%s query: %v", label, err)
		}
		defer func() { _ = rows.Close() }()
		var ids []string
		for rows.Next() {
			var (
				ecosystem, name, version, repositoryID, factID, sourceLocation sql.NullString
				sbtCrossVersion, sbtBinaryArtifact                             sql.NullString
				lockfile                                                       sql.NullBool
				keyHashLow24                                                   sql.NullInt64
				totalTargets, slotCount, windowSlot, slotSize                  int64
			)
			if err := rows.Scan(&ecosystem, &name, &version, &lockfile, &repositoryID, &factID,
				&sourceLocation, &sbtCrossVersion, &sbtBinaryArtifact, &keyHashLow24,
				&totalTargets, &slotCount, &windowSlot, &slotSize); err != nil {
				t.Fatalf("%s scan: %v", label, err)
			}
			if factID.Valid {
				ids = append(ids, factID.String)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("%s rows: %v", label, err)
		}
		slices.Sort(ids)
		return ids
	}
	want := []string{"code-dep-3", "null-dep-1", "null-dep-2"}
	if got := runIDs("shipped", shipped); !slices.Equal(got, want) {
		t.Fatalf("shipped NULL-parity IDs = %v, want %v", got, want)
	}
	if got := runIDs("unpruned", unpruned); !slices.Equal(got, want) {
		t.Fatalf("unpruned NULL-parity IDs = %v, want %v (parity baseline moved)", got, want)
	}
	if got := runIDs("strict", strict); !slices.Equal(got, []string{"code-dep-3"}) {
		t.Fatalf("strict NULL-parity IDs = %v, want [code-dep-3] (sensitivity check: strict must drop NULL rows)", got)
	}
}
