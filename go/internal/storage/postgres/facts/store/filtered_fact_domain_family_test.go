// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	"github.com/eshu-hq/eshu/go/internal/facts"
	supplyadvisory "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/advisory"
	supplyevidence "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"
	"github.com/jackc/pgx/v5/stdlib"
)

// TestFactsFilteredDomainFamilyDerivation pins the #13040 family threading
// in facts/store/filtered.go: ListFactsByKind computes the distinct domain
// families ONCE via facts.DomainFamilyForFactKind (first-seen order) and
// threads that slice into the first page, the tail-keys scan, and the PK
// hydration chunk. Any unregistered kind fails closed to the full 8-family
// slice so the read never errors and never drops rows.
func TestFactsFilteredDomainFamilyDerivation(t *testing.T) {
	t.Parallel()

	t.Run("distinct_first_seen_order", func(t *testing.T) {
		t.Parallel()
		got := pgshared.DomainFamiliesForFactKinds([]string{"file", "content_entity", "repository", "file"})
		want := []string{"code"}
		if !slices.Equal(got, want) {
			t.Fatalf("pgshared.DomainFamiliesForFactKinds() = %v, want %v", got, want)
		}
		got = pgshared.DomainFamiliesForFactKinds([]string{"file", "vulnerability.cve", "reducer_sbom_attestation_attachment"})
		want = []string{"code", "supply_chain", "reducer_derived"}
		if !slices.Equal(got, want) {
			t.Fatalf("pgshared.DomainFamiliesForFactKinds() = %v, want %v (first-seen order)", got, want)
		}
	})

	t.Run("single_kind_matches_registry", func(t *testing.T) {
		t.Parallel()
		for _, kind := range []string{"file", "content_entity", "vulnerability.cve", "sbom.component", "reducer_sbom_attestation_attachment"} {
			resolved, err := facts.DomainFamilyForFactKind(kind)
			if err != nil {
				t.Fatalf("DomainFamilyForFactKind(%q): %v", kind, err)
			}
			got := pgshared.DomainFamiliesForFactKinds([]string{kind})
			if !slices.Equal(got, []string{resolved}) {
				t.Fatalf("pgshared.DomainFamiliesForFactKinds([%q]) = %v, want [%q]", kind, got, resolved)
			}
		}
	})

	t.Run("unknown_kind_falls_back_to_all_eight", func(t *testing.T) {
		t.Parallel()
		if len(pgshared.AllDomainFamilies) != 8 {
			t.Fatalf("len(pgshared.AllDomainFamilies) = %d, want 8", len(pgshared.AllDomainFamilies))
		}
		distinct := map[string]struct{}{}
		for _, family := range facts.AllFactKindDomainFamilies() {
			distinct[string(family)] = struct{}{}
		}
		if len(distinct) != 8 {
			t.Fatalf("registry has %d distinct families, want 8", len(distinct))
		}
		for family := range distinct {
			if !slices.Contains(pgshared.AllDomainFamilies, family) {
				t.Fatalf("pgshared.AllDomainFamilies = %v, missing registry family %q", pgshared.AllDomainFamilies, family)
			}
		}
		for _, kinds := range [][]string{
			{"no.such.kind"},
			{"file", "no.such.kind"},
			{"", "   "},
		} {
			got := pgshared.DomainFamiliesForFactKinds(kinds)
			if !slices.Equal(got, pgshared.AllDomainFamilies) {
				t.Fatalf("pgshared.DomainFamiliesForFactKinds(%v) = %v, want full pgshared.AllDomainFamilies fallback (never an error)", kinds, got)
			}
		}
	})
}

// TestFactsFilteredQueriesCarryDomainFamilyPredicate pins the closed-enum
// literal `domain_family IN (...)` predicate on all FIVE facts/store/filtered.go
// statements (#13040 arbiter amendment): a generic-plan
// `domain_family = ANY($N::text[])` parameter does NOT prune at execution
// time on Postgres 18 (proven live: all 8 leaves scanned), while the
// baked-in literal prunes at plan time under both auto and
// force_generic_plan. Existing $1..$k parameters stay unrenumbered and the
// WHERE scope_id = / WHERE fact_id = anchors stay byte-identical so the
// protected static-snapshot variants inherit the predicate. The shipped
// consts bake the full 8-family list so they stay valid, executable SQL as
// written for sibling readers that reuse them raw; per-call narrowing
// replaces exactly that text.
func TestFactsFilteredQueriesCarryDomainFamilyPredicate(t *testing.T) {
	t.Parallel()

	familyPredicate := "AND domain_family IN (" + pgshared.AllDomainFamiliesPredicateLiteral + ")"

	cases := []struct {
		name      string
		query     string
		protected string
		anchors   []string
	}{
		{
			"listFactsByKindQuery", listFactsByKindQuery, protectedStaticFactsByKindQuery,
			[]string{"WHERE scope_id = $1", "AND generation_id = $2", "AND fact_kind = ANY($3::text[])", "LIMIT $4"},
		},
		{
			"listFactsByKindTailKeysQuery", listFactsByKindTailKeysQuery, protectedStaticFactsByKindTailKeysQuery,
			[]string{"WHERE scope_id = $1", "AND generation_id = $2", "AND fact_kind = ANY($3::text[])", "AND (observed_at, fact_id) > ($4::timestamptz, $5::text)"},
		},
		{
			"hydrateFactsByIDsQuery", hydrateFactsByIDsQuery, protectedStaticHydrateFactsByIDsQuery,
			[]string{"WHERE fact_id = ANY($1::text[])", "AND (scope_id || '') = $2", "AND (generation_id || '') = $3"},
		},
		{
			"listFactsByKindAndPayloadValueQuery", listFactsByKindAndPayloadValueQuery, protectedStaticFactsByPayloadQuery,
			[]string{"WHERE scope_id = $1", "AND generation_id = $2", "AND fact_kind = $3", "AND payload ->> $4 = ANY($5::text[])", "LIMIT $6"},
		},
		{
			"listFactsByKindAndPayloadValueCursorQuery", listFactsByKindAndPayloadValueCursorQuery, protectedStaticFactsByPayloadCursorQuery,
			[]string{"WHERE scope_id = $1", "AND generation_id = $2", "AND fact_kind = $3", "AND payload ->> $4 = ANY($5::text[])", "AND (observed_at, fact_id) > ($6::timestamptz, $7::text)", "LIMIT $8"},
		},
	}
	for _, tc := range cases {
		if got := strings.Count(tc.query, familyPredicate); got != 1 {
			t.Errorf("%s: has %d occurrences of %q, want exactly 1", tc.name, got, familyPredicate)
		}
		if strings.Contains(tc.query, "domain_family = ANY(") {
			t.Errorf("%s: still carries the generic-plan ANY parameter, which does not prune at execution time", tc.name)
		}
		for _, anchor := range tc.anchors {
			if !strings.Contains(tc.query, anchor) {
				t.Errorf("%s: anchor %q moved or renumbered (existing $1..$k parameters must stay put)", tc.name, anchor)
			}
		}
		if !strings.Contains(tc.protected, familyPredicate) {
			t.Errorf("%s: protected static variant did not inherit %q", tc.name, familyPredicate)
		}
		// The protected variants rewrite the WHERE anchor itself via
		// strings.Replace ("WHERE scope_id =" -> "WHERE <predicate> AND
		// scope_id ="), so only the predicate plus the surviving "AND ..."
		// tail of each anchor must remain.
		for _, anchor := range tc.anchors {
			tail := anchor
			if i := strings.Index(anchor, "WHERE "); i >= 0 {
				tail = "AND " + anchor[i+len("WHERE "):]
			}
			if !strings.Contains(tc.protected, tail) {
				t.Errorf("%s: protected static variant lost anchor tail %q", tc.name, tail)
			}
		}
		// The narrowed statement binds a closed-enum literal, never a
		// parameter or format verb: the raw const must already be valid SQL
		// for sibling readers that reuse it without narrowing.
		if strings.Contains(tc.query, "%s") || strings.Contains(tc.protected, "%s") {
			t.Errorf("%s: query text carries a format verb, which is a runtime syntax error for raw reuse", tc.name)
		}
		narrowed := pgshared.NarrowDomainFamilyPredicate(tc.query, []string{"code", "supply_chain"})
		if !strings.Contains(narrowed, "AND domain_family IN ('code','supply_chain')") {
			t.Errorf("%s: narrowed statement missing the literal predicate:\n%s", tc.name, narrowed)
		}
	}
	if pgshared.AllDomainFamiliesPredicateLiteral != "'code','documentation','cloud_infra','identity_secrets','kubernetes_runtime','supply_chain','operations','reducer_derived'" {
		t.Errorf("pgshared.AllDomainFamiliesPredicateLiteral = %q, want the pgshared.AllDomainFamilies rendering in registry order", pgshared.AllDomainFamiliesPredicateLiteral)
	}
}

// TestDomainFamilyListLiteralRendering pins the closed-enum literal the
// facts_filtered statements interpolate: exact quoting, first-seen order,
// and fail-closed full-8 fallback for empty or unregistered input.
func TestDomainFamilyListLiteralRendering(t *testing.T) {
	t.Parallel()

	if got, want := domainFamilyListLiteral([]string{"code"}), "'code'"; got != want {
		t.Fatalf("single family literal = %q, want %q", got, want)
	}
	if got, want := domainFamilyListLiteral([]string{"code", "supply_chain", "code"}), "'code','supply_chain','code'"; got != want {
		t.Fatalf("multi family literal = %q, want %q", got, want)
	}
	full := "'code','documentation','cloud_infra','identity_secrets','kubernetes_runtime','supply_chain','operations','reducer_derived'"
	for _, bad := range [][]string{nil, {}, {"code", "nope"}, {"'; DROP TABLE fact_records; --"}} {
		if got := domainFamilyListLiteral(bad); got != full {
			t.Fatalf("domainFamilyListLiteral(%v) = %q, want full 8-family fallback %q", bad, got, full)
		}
	}
}

// verify13040PartitionedPruningAndParityLive proves #13040 on an 8-leaf
// LIST-partitioned fact_records table in live PostgreSQL 18 under both
// plan_cache_mode=auto and plan_cache_mode=force_generic_plan:
//   - all 5 facts/store/filtered.go statements prune to exact target leaf(s) with
//     0/0 bidirectional EXCEPT ALL parity against stripped SQL and safe
//     unknown-kind fallback (0 rows, nil error),
//   - installed_advisory_targets.go (including sbom.component -> supply_chain
//     JOIN reducer_sbom_attestation_attachment -> reducer_derived),
//     supply_chain_impact_package_holders.go (supply_chain), and
//     supply_chain_impact_manifest_generation.go (code) prune strictly to
//     their exact target leaves with 0/0 parity.
func verify13040PartitionedPruningAndParityLive(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	now := time.Date(2026, time.December, 16, 13, 0, 0, 0, time.UTC)
	ts := now.Format(time.RFC3339)

	for _, stmt := range []string{
		fmt.Sprintf(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, active_generation_id, observed_at, ingested_at, status) VALUES
			('scope:13040:code', 'repository', 'git', 'scope:13040:code', 'git', 'scope:13040:code', NULL, '%s', '%s', 'active'),
			('scope:13040:sc', 'sbom', 'sbom', 'scope:13040:sc', 'sbom', 'scope:13040:sc', NULL, '%s', '%s', 'active')
			ON CONFLICT (scope_id) DO NOTHING`, ts, ts, ts, ts),
		fmt.Sprintf(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at) VALUES
			('gen:13040:code', 'scope:13040:code', 'synthetic', '%s', '%s', 'active', '%s'),
			('gen:13040:sc', 'scope:13040:sc', 'synthetic', '%s', '%s', 'active', '%s')
			ON CONFLICT (generation_id) DO NOTHING`, ts, ts, ts, ts, ts, ts),
		`UPDATE ingestion_scopes SET active_generation_id = 'gen:13040:code' WHERE scope_id = 'scope:13040:code'`,
		`UPDATE ingestion_scopes SET active_generation_id = 'gen:13040:sc' WHERE scope_id = 'scope:13040:sc'`,
		fmt.Sprintf(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload) VALUES
			('f13040:code:repo', 'scope:13040:code', 'gen:13040:code', 'repository', 'code', 'k:repo', 'git', 'k:repo', '%s', '%s', FALSE, '{"repo_id":"repo-13040"}'::jsonb),
			('f13040:code:dep', 'scope:13040:code', 'gen:13040:code', 'content_entity', 'code', 'k:dep', 'git', 'k:dep', '%s', '%s', FALSE, '{"repo_id":"repo-13040","entity_type":"Variable","entity_metadata":{"config_kind":"dependency"}}'::jsonb),
			('f13040:code:tomb', 'scope:13040:code', 'gen:13040:code', 'content_entity', 'code', 'k:tomb', 'git', 'k:tomb', '%s', '%s', TRUE, '{"repo_id":"repo-13040","entity_type":"Variable","entity_metadata":{"config_kind":"dependency"}}'::jsonb),
			('f13040:sc:os', 'scope:13040:sc', 'gen:13040:sc', 'vulnerability.os_package', 'supply_chain', 'k:os', 'osv', 'k:os', '%s', '%s', FALSE, '{"purl":"pkg:deb/debian/openssl@3.0.0"}'::jsonb),
			('f13040:sc:aff', 'scope:13040:sc', 'gen:13040:sc', 'vulnerability.affected_package', 'supply_chain', 'k:aff', 'osv', 'k:aff', '%s', '%s', FALSE, '{"ecosystem":"npm","package_name":"lodash"}'::jsonb),
			('f13040:sc:alert', 'scope:13040:sc', 'gen:13040:sc', 'security_alert.repository_alert', 'supply_chain', 'k:alert', 'github', 'k:alert', '%s', '%s', FALSE, '{"repository_id":"repo-13040"}'::jsonb),
			('f13040:sc:sbom', 'scope:13040:sc', 'gen:13040:sc', 'sbom.component', 'supply_chain', 'k:sbom', 'sbom', 'k:sbom', '%s', '%s', FALSE, '{"document_id":"doc-13040","purl":"pkg:npm/lodash@4.17.21","name":"lodash","version":"4.17.21","cpe":"cpe:2.3:a:vendor:app:1.0:*:*:*:*:*:*:*"}'::jsonb),
			('f13040:rd:att', 'scope:13040:sc', 'gen:13040:sc', 'reducer_sbom_attestation_attachment', 'reducer_derived', 'k:att', 'reducer', 'k:att', '%s', '%s', FALSE, '{"document_id":"doc-13040","repository_id":"repo-13040","attachment_status":"attached_verified","subject_digest":"sha256:abc"}'::jsonb)
			ON CONFLICT (domain_family, fact_id) DO NOTHING`, ts, ts, ts, ts, ts, ts, ts, ts, ts, ts, ts, ts, ts, ts, ts, ts),
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed 13040 partitioned corpus: %v", err)
		}
	}

	// Verify unknown-kind fallback returns 0 rows and nil error.
	store := NewFactStore(SQLDB{DB: db})
	unknownRows, err := store.ListFactsByKind(ctx, "scope:13040:code", "gen:13040:code", []string{"unregistered.kind.13040"})
	if err != nil || len(unknownRows) != 0 {
		t.Fatalf("unknown-kind ListFactsByKind = (%v, %v), want ([], nil)", unknownRows, err)
	}

	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("open pinned conn for 13040 explain: %v", err)
	}
	defer func() { _ = conn.Close() }()

	beforeObs := now.Add(-time.Minute)
	checks := []struct {
		name         string
		query        string
		stripTargets []string
		args         []any
		wantLeaves   []string
		wantMinRows  int
	}{
		{
			name:         "facts_filtered_first_page_code",
			query:        pgshared.NarrowDomainFamilyPredicate(listFactsByKindQuery, []string{"code"}),
			stripTargets: []string{"AND domain_family IN ('code')"},
			args:         []any{"scope:13040:code", "gen:13040:code", []string{"repository", "content_entity"}, 50},
			wantLeaves:   []string{"fact_records_code"},
			wantMinRows:  3,
		},
		{
			name:         "facts_filtered_tail_keys_code",
			query:        pgshared.NarrowDomainFamilyPredicate(listFactsByKindTailKeysQuery, []string{"code"}),
			stripTargets: []string{"AND domain_family IN ('code')"},
			args:         []any{"scope:13040:code", "gen:13040:code", []string{"repository", "content_entity"}, beforeObs, ""},
			wantLeaves:   []string{"fact_records_code"},
			wantMinRows:  3,
		},
		{
			name:         "facts_filtered_hydrate_multi_family",
			query:        pgshared.NarrowDomainFamilyPredicate(hydrateFactsByIDsQuery, []string{"code", "supply_chain"}),
			stripTargets: []string{"AND domain_family IN ('code','supply_chain')"},
			args:         []any{[]string{"f13040:code:repo"}, "scope:13040:code", "gen:13040:code"},
			wantLeaves:   []string{"fact_records_code", "fact_records_supply_chain"},
			wantMinRows:  1,
		},
		{
			name:         "facts_filtered_payload_first_page",
			query:        pgshared.NarrowDomainFamilyPredicate(listFactsByKindAndPayloadValueQuery, []string{"code"}),
			stripTargets: []string{"AND domain_family IN ('code')"},
			args:         []any{"scope:13040:code", "gen:13040:code", "content_entity", "repo_id", []string{"repo-13040"}, 50},
			wantLeaves:   []string{"fact_records_code"},
			wantMinRows:  2,
		},
		{
			name:         "facts_filtered_payload_cursor",
			query:        pgshared.NarrowDomainFamilyPredicate(listFactsByKindAndPayloadValueCursorQuery, []string{"code"}),
			stripTargets: []string{"AND domain_family IN ('code')"},
			args:         []any{"scope:13040:code", "gen:13040:code", "content_entity", "repo_id", []string{"repo-13040"}, beforeObs, "", 50},
			wantLeaves:   []string{"fact_records_code"},
			wantMinRows:  2,
		},
		{
			name:         "installed_advisory_targets_sbom_component_and_attachment",
			query:        supplyadvisory.ListSBOMComponentAdvisoryTargetsQuery,
			stripTargets: []string{"AND component.domain_family = 'supply_chain'", "AND attachment.domain_family = 'reducer_derived'"},
			args:         []any{[]string{"npm"}, 50, int64(0)},
			wantLeaves:   []string{"fact_records_supply_chain", "fact_records_reducer_derived"},
			wantMinRows:  1,
		},
		{
			name:         "package_holders_alert_candidates",
			query:        supplyevidence.FindAlertHolderCandidatesQuery,
			stripTargets: []string{"AND fact.domain_family = 'supply_chain'"},
			args:         []any{[]string{"repo-13040"}, "scope:other"},
			wantLeaves:   []string{"fact_records_supply_chain"},
			wantMinRows:  1,
		},
		{
			name:         "manifest_generation_repository_union",
			query:        supplyevidence.ManifestGenerationRepositoryQuery,
			stripTargets: []string{"AND fact.domain_family = 'code'"},
			args:         []any{"scope:13040:code", "gen:13040:code"},
			wantLeaves:   []string{"fact_records_code"},
			wantMinRows:  1,
		},
		{
			name:         "manifest_generation_tombstone",
			query:        supplyevidence.ManifestGenerationTombstoneQuery,
			stripTargets: []string{"AND fact.domain_family = 'code'"},
			args:         []any{"scope:13040:code", "gen:13040:code"},
			wantLeaves:   []string{"fact_records_code"},
			wantMinRows:  1,
		},
	}

	explainLines := func(label, sqlText string, args ...any) string {
		t.Helper()
		rows, err := conn.QueryContext(ctx, sqlText, args...)
		if err != nil {
			t.Fatalf("%s exec EXPLAIN: %v", label, err)
		}
		defer func() { _ = rows.Close() }()
		var lines []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("%s scan EXPLAIN: %v", label, err)
			}
			lines = append(lines, line)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("%s rows.Err: %v", label, err)
		}
		return strings.Join(lines, "\n")
	}

	explainGenericPlan := func(label, sqlText string) string {
		t.Helper()
		var lines []string
		err := conn.Raw(func(driverConn any) error {
			sc, ok := driverConn.(*stdlib.Conn)
			if !ok {
				return fmt.Errorf("unexpected driver conn %T", driverConn)
			}
			res, err := sc.Conn().PgConn().Exec(ctx, "EXPLAIN (GENERIC_PLAN) "+sqlText).ReadAll()
			if err != nil {
				return err
			}
			for _, r := range res {
				for _, row := range r.Rows {
					if len(row) > 0 {
						lines = append(lines, string(row[0]))
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("%s exec EXPLAIN (GENERIC_PLAN): %v", label, err)
		}
		return strings.Join(lines, "\n")
	}

	// Negative control: prove EXPLAIN (GENERIC_PLAN) catches an unpruned
	// parameterized `domain_family = ANY($1::text[])` scanning all 8 leaves,
	// so the generic-plan harness below cannot false-green.
	negPlan := explainGenericPlan("generic_plan_negative_control",
		`SELECT fact_id FROM fact_records WHERE domain_family = ANY($1::text[])`)
	if !strings.Contains(negPlan, "$1") || !strings.Contains(negPlan, "fact_records_operations") {
		t.Fatalf("EXPLAIN (GENERIC_PLAN) negative control did not show unpruned generic scan:\n%s", negPlan)
	}

	for _, tc := range checks {
		plans := []struct {
			mode string
			plan string
		}{
			{
				mode: "auto",
				plan: explainLines(tc.name+" (auto)", "EXPLAIN (ANALYZE, BUFFERS) "+tc.query, tc.args...),
			},
			{
				mode: "generic_plan",
				plan: explainGenericPlan(tc.name+" (generic_plan)", tc.query),
			},
		}
		for _, p := range plans {
			if p.mode == "generic_plan" && !strings.Contains(p.plan, "$1") {
				t.Errorf("%s (%s) missing $1 generic placeholder in plan:\n%s", tc.name, p.mode, p.plan)
			}
			for _, family := range allEightFactRecordPartitions {
				leaf := "fact_records_" + family
				if !slices.Contains(tc.wantLeaves, leaf) && strings.Contains(p.plan, leaf) {
					t.Errorf("%s (%s) scanned unpruned partition %s:\n%s", tc.name, p.mode, leaf, p.plan)
				}
			}
			for _, leaf := range tc.wantLeaves {
				if !strings.Contains(p.plan, leaf) {
					t.Errorf("%s (%s) did not reference expected partition %s:\n%s", tc.name, p.mode, leaf, p.plan)
				}
			}
		}

		// Bidirectional EXCEPT ALL parity against stripped (unpruned) query.
		stripped := tc.query
		for _, tok := range tc.stripTargets {
			if !strings.Contains(stripped, tok) {
				t.Fatalf("%s: strip token %q not found in query", tc.name, tok)
			}
			stripped = strings.ReplaceAll(stripped, tok, "")
		}
		var prunedCount, diffA, diffB int
		paritySQL := fmt.Sprintf(`
WITH p AS (%s), u AS (%s)
SELECT (SELECT count(*) FROM p),
       (SELECT count(*) FROM (SELECT * FROM p EXCEPT ALL SELECT * FROM u) AS d1),
       (SELECT count(*) FROM (SELECT * FROM u EXCEPT ALL SELECT * FROM p) AS d2)`,
			strings.TrimSpace(tc.query), strings.TrimSpace(stripped))
		if err := conn.QueryRowContext(ctx, paritySQL, tc.args...).Scan(&prunedCount, &diffA, &diffB); err != nil {
			t.Fatalf("%s parity check failed: %v", tc.name, err)
		}
		if prunedCount < tc.wantMinRows {
			t.Errorf("%s returned %d rows, want >= %d", tc.name, prunedCount, tc.wantMinRows)
		}
		if diffA != 0 || diffB != 0 {
			t.Errorf("%s EXCEPT ALL parity mismatch: pruned\\unpruned=%d unpruned\\pruned=%d", tc.name, diffA, diffB)
		}
	}
	_, _ = conn.ExecContext(ctx, "RESET plan_cache_mode")
}
