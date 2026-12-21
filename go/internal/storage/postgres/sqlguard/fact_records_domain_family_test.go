// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sqlguard

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// factRecordsReadPattern matches a FROM or JOIN clause reading the fact_records
// parent table (optional ONLY, optional public schema) and captures an optional
// table alias. The trailing \b rejects fact_records_<leaf> partition leaves
// (already partition-scoped) because _ is a word character.
var factRecordsReadPattern = regexp.MustCompile(
	`(?i)\b(?:FROM|JOIN)\s+(?:ONLY\s+)?(?:public\.)?fact_records\b(?:\s+(?:AS\s+)?([a-z_][a-z0-9_]*))?`,
)

// factRecordsNonAliasKeywords lists SQL keywords that can follow an unaliased
// "FROM fact_records" / "JOIN fact_records" and must not be mistaken for an
// alias.
var factRecordsNonAliasKeywords = map[string]struct{}{
	"where": {}, "join": {}, "left": {}, "right": {}, "inner": {}, "outer": {},
	"full": {}, "cross": {}, "natural": {}, "on": {}, "using": {}, "set": {},
	"order": {}, "group": {}, "having": {}, "limit": {}, "offset": {},
	"union": {}, "except": {}, "intersect": {}, "returning": {}, "values": {},
	"for": {}, "window": {}, "fetch": {}, "lateral": {},
}

// factRecordsFixedKindEqPattern matches a fixed fact_kind equality predicate,
// optionally alias-qualified. Parameterized (= $1, = ANY(...)), Sprintf
// template (= '%s'), and inequality (<>, !=) shapes do not match: callers may
// pass cross-family kinds at runtime through parameters and format args, and
// inequalities cannot prune to one family.
var factRecordsFixedKindEqPattern = regexp.MustCompile(
	`(?i)(?:\b([a-z_][a-z0-9_]*)\.)?\bfact_kind\s*=\s*'[^'%]+'`,
)

// factRecordsFixedKindInPattern matches a fixed fact_kind IN-list predicate,
// optionally alias-qualified, whose every element is a %-free string literal.
// Mixed IN ('a', $1), Sprintf IN ('%s', ...), subselect, and NOT IN shapes do
// not match.
var factRecordsFixedKindInPattern = regexp.MustCompile(
	`(?i)(?:\b([a-z_][a-z0-9_]*)\.)?\bfact_kind\s+IN\b\s*\(\s*'[^'%]+'(?:\s*,\s*'[^'%]+')*\s*\)`,
)

// factRecordsDomainFamilyPredicatePattern matches a domain_family filter
// predicate, optionally alias-qualified: domain_family followed by = or IN
// (matching = 'code', = ANY(...), (= 'code' OR ... IS NULL), and IN (...)).
// Standalone IS NOT NULL / IS DISTINCT FROM / IS NULL do not prune partitions
// and intentionally do not match. Bare SELECT-list, ORDER BY, and GROUP BY
// mentions do not match, and fact_domain_family(...) does not match (\b rejects
// the _ prefix).
var factRecordsDomainFamilyPredicatePattern = regexp.MustCompile(
	`(?i)(?:\b([a-z_][a-z0-9_]*)\.)?\bdomain_family\b\s*(?:=|IN\b)`,
)

// factRecordsClauseKeywordPattern locates SQL clause openers to determine
// whether a predicate sits inside a real WHERE/ON filter clause rather than a
// SELECT projection, HAVING, ORDER BY, GROUP BY, SET, or RETURNING clause.
var factRecordsClauseKeywordPattern = regexp.MustCompile(
	`(?i)\b(?:SELECT|FROM|WHERE|ON|HAVING|ORDER\s+BY|GROUP\s+BY|RETURNING|SET|VALUES)\b`,
)

// factRecordsFilterWherePrefixPattern matches an aggregate FILTER (WHERE ...)
// clause whose open parenthesis has not closed before the predicate; aggregate
// FILTER clauses categorize rows inside a SELECT list rather than filtering
// partition scans.
var factRecordsFilterWherePrefixPattern = regexp.MustCompile(`(?i)\bFILTER\s*\(\s*WHERE\b[^)]*$`)

// factRecordsDomainFamilyDDLPattern skips DDL statements, whose index and table
// definitions may name fact_records and fact_kind without reading rows.
var factRecordsDomainFamilyDDLPattern = regexp.MustCompile(
	`(?i)^\s*(?:CREATE|ALTER|DROP|TRUNCATE)\b`,
)

// factRecordsCaseWhenPrefixPattern matches a CASE WHEN opener (WHEN optionally
// followed by open parens) at the end of the text preceding a fact_kind
// comparison. CASE WHEN arms categorize rows without filtering them, so they
// can never prune partitions and must not count as fixed-kind constraints.
var factRecordsCaseWhenPrefixPattern = regexp.MustCompile(`(?i)\bWHEN\s*\(*\s*$`)

// factRecordsDomainFamilyAllowlist pins the exact per-file counts of
// pre-existing unpruned fixed-fact_kind fact_records reads in production Go
// code. Burn-down target: #13121. Any new site, any count increase, or any
// fixed site left listed fails TestNoNewUnprunedFactRecordsDomainFamilyReads.
var factRecordsDomainFamilyAllowlist = map[string]int{
	"go/internal/query/cloud_resource_owner_backfill.go":                             3,
	"go/internal/query/iac/inventory_postgres.go":                                    2,
	"go/internal/reducer/cicdrun/completion_write.go":                                1,
	"go/internal/reducer/containerimage/container_image_identity_support_writer.go":  1,
	"go/internal/reducer/containerimage/container_image_identity_writer_atomic.go":   3,
	"go/internal/storage/postgres/activation/backlog.go":                             1,
	"go/internal/storage/postgres/activation/sql.go":                                 1,
	"go/internal/storage/postgres/advisory/rollup/sql.go":                            2,
	"go/internal/storage/postgres/advisory/rollup/sql_recompute.go":                  1,
	"go/internal/storage/postgres/alert_reconciliation_keys.go":                      1,
	"go/internal/storage/postgres/aws/cloud/store.go":                                1,
	"go/internal/storage/postgres/backfill/deferred_facts.go":                        1,
	"go/internal/storage/postgres/backfill/deferred_facts_query.go":                  1,
	"go/internal/storage/postgres/backfill/generation_guard.go":                      1,
	"go/internal/storage/postgres/backfill/scoped_facts.go":                          3,
	"go/internal/storage/postgres/backfill/scoped_facts_keyed.go":                    6,
	"go/internal/storage/postgres/backfill/scoped_partitions.go":                     4,
	"go/internal/storage/postgres/cloud/dns/account_resources.go":                    8,
	"go/internal/storage/postgres/cloud/ownership/workflow_deploy_target_lookup.go":  1,
	"go/internal/storage/postgres/cloud/ownership/workflow_image_lookup.go":          1,
	"go/internal/storage/postgres/cloud_identity_policy_evidence_sql.go":             1,
	"go/internal/storage/postgres/cloud_resource_change_evidence_sql.go":             1,
	"go/internal/storage/postgres/cloud_resource_liveness.go":                        2,
	"go/internal/storage/postgres/cloud_tag_evidence_sql.go":                         1,
	"go/internal/storage/postgres/cloudflare/queries.go":                             3,
	"go/internal/storage/postgres/code/reachability/loader.go":                       1,
	"go/internal/storage/postgres/container_image_identity_cutover.go":               1,
	"go/internal/storage/postgres/container_image_identity_held_support.go":          1,
	"go/internal/storage/postgres/crossplane/query.go":                               1,
	"go/internal/storage/postgres/crossplane/sweep.go":                               1,
	"go/internal/storage/postgres/delta_overlay_query.go":                            1,
	"go/internal/storage/postgres/delta_union_completeness.go":                       1,
	"go/internal/storage/postgres/ecs_binding_declaration_census.go":                 1,
	"go/internal/storage/postgres/facts_active_cicd_workflow_image.go":               1,
	"go/internal/storage/postgres/facts_active_code_call_symbols.go":                 2,
	"go/internal/storage/postgres/facts_active_container_image_ci.go":                1,
	"go/internal/storage/postgres/facts_active_container_image_identity_warnings.go": 1,
	"go/internal/storage/postgres/facts_active_container_image_slsa.go":              1,
	"go/internal/storage/postgres/facts_active_crossplane_xrd.go":                    2,
	"go/internal/storage/postgres/facts_active_package_ownership.go":                 2,
	"go/internal/storage/postgres/facts_active_security_alert_reconciliation.go":     1,
	"go/internal/storage/postgres/facts_cicd_run_history.go":                         1,
	"go/internal/storage/postgres/generation_lifecycle_sql.go":                       1,
	"go/internal/storage/postgres/gomodules/store.go":                                2,
	"go/internal/storage/postgres/graph/owner/origin_backfill.go":                    5,
	"go/internal/storage/postgres/graph/owner/origin_prune.go":                       1,
	"go/internal/storage/postgres/incident/repository_correlation_loader.go":         1,
	"go/internal/storage/postgres/incident/tracking_urls.go":                         1,
	"go/internal/storage/postgres/infra/inventory/retention.go":                      1,
	"go/internal/storage/postgres/ingestion_queries.go":                              1,
	"go/internal/storage/postgres/multi_cloud_runtime_drift_evidence_sql.go":         2,
	"go/internal/storage/postgres/osv_delta_changed_names.go":                        1,
	"go/internal/storage/postgres/package_manifest_consumption_backfill.go":          2,
	"go/internal/storage/postgres/reducer_graph_drain.go":                            2,
	"go/internal/storage/postgres/relationship_backstop_store.go":                    1,
	"go/internal/storage/postgres/relationship_store.go":                             1,
	"go/internal/storage/postgres/repo_scope_resolver.go":                            1,
	"go/internal/storage/postgres/repository_freshness_sql.go":                       1,
	"go/internal/storage/postgres/repository_retirements_capture.go":                 1,
	"go/internal/storage/postgres/scanner_running_images.go":                         1,
	"go/internal/storage/postgres/security/cloudtrail/queries.go":                    6,
	"go/internal/storage/postgres/security/coverage/matrix_sql.go":                   3,
	"go/internal/storage/postgres/security/coverage/store.go":                        3,
	"go/internal/storage/postgres/service_catalog_id_resolver.go":                    1,
	"go/internal/storage/postgres/service_catalog_runtime_retrigger.go":              1,
	"go/internal/storage/postgres/service_documentation_evidence.go":                 1,
	"go/internal/storage/postgres/service_incident_evidence_loader.go":               1,
	"go/internal/storage/postgres/ssm_host_fact_envelopes.go":                        1,
	"go/internal/storage/postgres/status_aws_cloud.go":                               1,
	"go/internal/storage/postgres/status_registry.go":                                1,
	"go/internal/storage/postgres/stored_advisory_names.go":                          1,
	"go/internal/storage/postgres/successor_guard.go":                                1,
	"go/internal/storage/postgres/supply/chain/index/asset.go":                       2,
	"go/internal/storage/postgres/supply/chain/index/backfill.go":                    2,
	"go/internal/storage/postgres/supply/chain/index/catalog.go":                     1,
	"go/internal/storage/postgres/supply_chain_impact_authorized_targets.go":         1,
	"go/internal/storage/postgres/terraform/state/status.go":                         1,
	"go/internal/storage/postgres/vulnerability_suppression_store.go":                1,
}

// factRecordsSingleLineStringPattern blanks balanced single-line SQL string
// literals without letting an unpaired quote from a Go concat fragment swallow
// subsequent SQL clauses.
var factRecordsSingleLineStringPattern = regexp.MustCompile(`'[^'\n]*'`)

// factRecordsDistinctFromPattern strips IS [NOT] DISTINCT FROM before clause
// scanning so its FROM keyword never resets an active WHERE clause.
var factRecordsDistinctFromPattern = regexp.MustCompile(`(?i)\bIS\s+(?:NOT\s+)?DISTINCT\s+FROM\b`)

// factRecordsIsInFilterClause reports whether pos in stmt sits inside a
// WHERE or JOIN ON filter clause (excluding CASE WHEN categorizations and
// aggregate FILTER (WHERE ...) clauses, as well as SELECT/ORDER BY/GROUP BY/
// HAVING projections).
func factRecordsIsInFilterClause(stmt string, pos int) bool {
	prefix := factRecordsSingleLineStringPattern.ReplaceAllString(stmt[:pos], "''")
	prefix = factRecordsDistinctFromPattern.ReplaceAllString(prefix, " ")
	if factRecordsCaseWhenPrefixPattern.MatchString(prefix) {
		return false
	}
	if factRecordsFilterWherePrefixPattern.MatchString(prefix) {
		return false
	}
	matches := factRecordsClauseKeywordPattern.FindAllString(prefix, -1)
	if len(matches) == 0 {
		return false
	}
	last := strings.ToUpper(strings.TrimSpace(matches[len(matches)-1]))
	return last == "WHERE" || last == "ON"
}

// factRecordsReadAliases extracts the lowercased alias set bound to
// fact_records in FROM/JOIN clauses. Returns found=false when stmt does not
// read fact_records. An unaliased FROM/JOIN fact_records records "" and
// "fact_records".
func factRecordsReadAliases(stmt string) (aliases map[string]struct{}, found bool) {
	matches := factRecordsReadPattern.FindAllStringSubmatch(stmt, -1)
	if len(matches) == 0 {
		return nil, false
	}
	aliases = make(map[string]struct{}, len(matches))
	for _, m := range matches {
		alias := strings.ToLower(m[1])
		if alias == "" {
			aliases[""] = struct{}{}
			aliases["fact_records"] = struct{}{}
			continue
		}
		if _, isKeyword := factRecordsNonAliasKeywords[alias]; isKeyword {
			aliases[""] = struct{}{}
			aliases["fact_records"] = struct{}{}
			continue
		}
		aliases[alias] = struct{}{}
	}
	return aliases, true
}

// factRecordsDomainFamilyKindQualifiers returns the lowercased qualifier of
// every fixed fact_kind filter predicate (= 'lit' or IN ('lit', ...)) inside a
// WHERE/ON clause, with "" for unqualified predicates.
func factRecordsDomainFamilyKindQualifiers(stmt string) []string {
	var quals []string
	collect := func(re *regexp.Regexp) {
		for _, m := range re.FindAllStringSubmatchIndex(stmt, -1) {
			if !factRecordsIsInFilterClause(stmt, m[0]) {
				continue
			}
			qual := ""
			if m[2] >= 0 {
				qual = strings.ToLower(stmt[m[2]:m[3]])
			}
			quals = append(quals, qual)
		}
	}
	collect(factRecordsFixedKindEqPattern)
	collect(factRecordsFixedKindInPattern)
	return quals
}

// factRecordsDomainFamilyPredicateQuals returns the lowercased qualifier set of
// every domain_family filter predicate (= or IN) inside a WHERE/ON clause, with
// "" marking an unqualified predicate.
func factRecordsDomainFamilyPredicateQuals(stmt string) map[string]struct{} {
	quals := map[string]struct{}{}
	for _, m := range factRecordsDomainFamilyPredicatePattern.FindAllStringSubmatchIndex(stmt, -1) {
		if !factRecordsIsInFilterClause(stmt, m[0]) {
			continue
		}
		qual := ""
		if m[2] >= 0 {
			qual = strings.ToLower(stmt[m[2]:m[3]])
		}
		quals[qual] = struct{}{}
	}
	return quals
}

// isUnprunedFactRecordsDomainFamilyRead reports whether one comment-stripped
// SQL statement reads fact_records with a fixed fact_kind WHERE/ON predicate on
// a fact_records alias that lacks its alias's domain_family (= or IN) filter.
// Qualified q.fact_kind predicates on non-fact_records aliases (such as outer
// CTE or LATERAL aliases over already-pruned fact_records subqueries) are
// ignored; an unqualified fact_kind predicate falls back to any statement-level
// domain_family filter predicate.
func isUnprunedFactRecordsDomainFamilyRead(stmt string) bool {
	if factRecordsDomainFamilyDDLPattern.MatchString(stmt) {
		return false
	}
	aliases, found := factRecordsReadAliases(stmt)
	if !found {
		return false
	}
	kinds := factRecordsDomainFamilyKindQualifiers(stmt)
	if len(kinds) == 0 {
		return false
	}
	preds := factRecordsDomainFamilyPredicateQuals(stmt)
	allAliasesPruned := func() bool {
		if len(preds) == 0 {
			return false
		}
		for alias := range aliases {
			if alias == "" || alias == "fact_records" {
				continue
			}
			if _, ok := preds[alias]; !ok {
				return false
			}
		}
		return true
	}
	for _, q := range kinds {
		if q == "" {
			if len(preds) == 0 {
				return true
			}
			continue
		}
		if _, isFactRecordsAlias := aliases[q]; isFactRecordsAlias {
			if _, ok := preds[q]; !ok {
				return true
			}
			continue
		}
		if !allAliasesPruned() {
			return true
		}
	}
	return false
}

func scanFactRecordsDomainFamilyInLiterals(literals []goStringLiteral) (map[string]int, []string) {
	counts := make(map[string]int)
	var sites []string
	for _, lit := range literals {
		cleaned := stripSQLComments(lit.value)
		for _, stmt := range splitSQLStatements(cleaned) {
			if !isUnprunedFactRecordsDomainFamilyRead(stmt.text) {
				continue
			}
			counts[lit.file]++
			matchLine := lit.line + stmt.startLine - 1
			snippet := collapseWhitespace(stmt.text, 120)
			sites = append(sites, fmt.Sprintf("%s:%d: %s", lit.file, matchLine, snippet))
		}
	}
	return counts, sites
}

// TestNoNewUnprunedFactRecordsDomainFamilyReads sweeps every non-test Go source
// file under go/ (folding package-level const/var and immutable local string
// concatenations) and enforces the exact-count burn-down allowlist on
// fact_records reads that pin fact_kind to fixed literals without a
// domain_family partition-pruning predicate (#13139, burn-down #13121).
func TestNoNewUnprunedFactRecordsDomainFamilyReads(t *testing.T) {
	t.Parallel()
	repoRoot := repoRootFromTest(t)
	literals := repoGoStringLiterals(t, repoRoot)
	if len(literals) < minGoStringLiterals {
		t.Fatalf("examined %d Go string literals, want at least %d", len(literals), minGoStringLiterals)
	}
	t.Logf("fact_records domain_family guardrail examined %d Go string literals", len(literals))

	counts, sites := scanFactRecordsDomainFamilyInLiterals(literals)
	if violations := evaluateAllowlistRatchet(counts, factRecordsDomainFamilyAllowlist); len(violations) > 0 {
		t.Fatalf(
			"unpruned fixed-fact_kind fact_records read guardrail failed (#13139, burn-down #13121):\n%s\n\nall matched sites:\n%s",
			strings.Join(violations, "\n"),
			strings.Join(sites, "\n"),
		)
	}
}

// TestFactRecordsDomainFamilyDetector proves RED-on-violation and GREEN-on-clean
// across unqualified and aliased =/IN predicates, multi-alias joins where only
// one alias filters domain_family, SELECT-projection-only domain_family,
// NULL-admitting and IN family predicates, parameterized, Sprintf-template,
// CASE WHEN, and negated kinds, comments, INSERTs, partition leaves, and DDL.
func TestFactRecordsDomainFamilyDetector(t *testing.T) {
	t.Parallel()
	badCases := []struct {
		name string
		sql  string
		want int
	}{
		{"unqualified_eq", `SELECT * FROM fact_records WHERE scope_id = $1 AND fact_kind = 'file'`, 1},
		{"aliased_eq", `SELECT * FROM fact_records AS f WHERE f.scope_id = $1 AND f.fact_kind = 'file'`, 1},
		{"no_space_eq", `SELECT * FROM fact_records WHERE fact_kind='file'`, 1},
		{"in_list", `SELECT * FROM fact_records WHERE fact_kind IN ('file', 'repository')`, 1},
		{"multiline_in_list", "SELECT *\nFROM fact_records AS fact\nWHERE fact.fact_kind IN (\n  'file',\n  'repository'\n)", 1},
		{"multi_alias_one_unpruned", `SELECT * FROM fact_records AS a JOIN fact_records AS b ON b.scope_id = a.scope_id WHERE a.fact_kind = 'file' AND a.domain_family = 'code' AND b.fact_kind = 'aws_resource'`, 1},
		{"select_projection_only", `SELECT fact.domain_family FROM fact_records AS fact WHERE fact.fact_kind = 'file'`, 1},
		{"order_by_only", `SELECT * FROM fact_records AS f WHERE f.fact_kind = 'file' ORDER BY f.domain_family`, 1},
		{"delete_unpruned", `DELETE FROM fact_records AS fact WHERE fact.scope_id = $1 AND fact.fact_kind = 'reducer_x'`, 1},
		{"case_insensitive", `select * from FACT_RECORDS where FACT_KIND = 'file'`, 1},
		{"public_schema", `SELECT * FROM public.fact_records WHERE fact_kind = 'file'`, 1},
		{"only_parent", `SELECT * FROM ONLY fact_records WHERE fact_kind = 'file'`, 1},
		{"join_form", `SELECT * FROM scopes JOIN fact_records AS f ON f.scope_id = scopes.id WHERE f.fact_kind = 'file'`, 1},
		{"on_clause_kind_unpruned", `SELECT * FROM scopes JOIN fact_records AS f ON f.scope_id = scopes.id AND f.fact_kind = 'file'`, 1},
		{"select_subquery_unpruned", `SELECT EXISTS (SELECT 1 FROM fact_records AS f WHERE f.fact_kind = 'file')`, 1},
		{"is_not_null_bypass", `SELECT * FROM fact_records AS f WHERE f.fact_kind = 'file' AND f.domain_family IS NOT NULL`, 1},
		{"is_distinct_from_bypass", `SELECT * FROM fact_records AS f WHERE f.fact_kind = 'file' AND f.domain_family IS DISTINCT FROM 'other'`, 1},
		{"standalone_is_null_bypass", `SELECT * FROM fact_records AS f WHERE f.fact_kind = 'file' AND f.domain_family IS NULL`, 1},
		{"case_when_domain_family_bypass", `SELECT CASE WHEN f.domain_family = 'code' THEN 1 ELSE 0 END FROM fact_records AS f WHERE f.fact_kind = 'file'`, 1},
		{"select_bool_domain_family_bypass", `SELECT (f.domain_family = 'code') FROM fact_records AS f WHERE f.fact_kind = 'file'`, 1},
		{"sprintf_plus_fixed_second_alias", `SELECT * FROM fact_records AS a JOIN fact_records AS b ON b.scope_id = a.scope_id WHERE a.fact_kind = '%s' AND b.fact_kind = 'file'`, 1},
		{"distinct_from_stays_in_where", `SELECT * FROM fact_records AS f WHERE f.scope_id IS NOT DISTINCT FROM $1 AND f.fact_kind = 'terraform_state_resource'`, 1},
		{"unpruned_lateral_outer_alias", `SELECT fact.fact_id FROM scopes JOIN LATERAL (SELECT f.* FROM fact_records AS f WHERE f.fact_id = scopes.id) AS fact ON true WHERE fact.fact_kind IN ('file', 'content')`, 1},
		{"case_plus_where_filter", `SELECT CASE WHEN f.fact_kind = 'x' THEN 1 ELSE 0 END FROM fact_records AS f WHERE f.fact_kind = 'file'`, 1},
		{"two_statements", `SELECT * FROM fact_records WHERE fact_kind = 'file'; DELETE FROM fact_records WHERE fact_kind = 'repository';`, 2},
	}
	for _, tc := range badCases {
		lit := goStringLiteral{file: "bad.go", line: 1, value: tc.sql}
		counts, sites := scanFactRecordsDomainFamilyInLiterals([]goStringLiteral{lit})
		if counts["bad.go"] != tc.want {
			t.Errorf("bad case %s: got %d matches (sites=%v), want %d", tc.name, counts["bad.go"], sites, tc.want)
		}
	}

	cleanCases := []struct {
		name string
		sql  string
	}{
		{"null_admitting_eq", `SELECT * FROM fact_records AS f WHERE f.fact_kind = 'file' AND (f.domain_family = 'code' OR f.domain_family IS NULL)`},
		{"in_family", `SELECT * FROM fact_records AS f WHERE f.fact_kind IN ('file') AND f.domain_family IN ('code', 'cloud_infra')`},
		{"unqualified_family", `SELECT * FROM fact_records WHERE fact_kind = 'file' AND domain_family = 'code'`},
		{"on_clause_prune", `SELECT * FROM scopes JOIN fact_records AS f ON f.scope_id = scopes.id AND f.domain_family = 'code' WHERE f.fact_kind = 'file'`},
		{"both_aliases_pruned", `SELECT * FROM fact_records AS a JOIN fact_records AS b ON b.scope_id = a.scope_id WHERE a.fact_kind = 'file' AND a.domain_family = 'code' AND b.fact_kind = 'aws_resource' AND b.domain_family = 'cloud_infra'`},
		{"parameterized_eq", `SELECT * FROM fact_records WHERE fact_kind = $1`},
		{"parameterized_any", `SELECT * FROM fact_records AS fact WHERE fact.fact_kind = ANY($1::text[])`},
		{"not_equal", `SELECT * FROM fact_records WHERE fact_kind <> 'file'`},
		{"bang_equal", `SELECT * FROM fact_records WHERE fact_kind != 'file'`},
		{"not_in", `SELECT * FROM fact_records WHERE fact_kind NOT IN ('file', 'repository')`},
		{"mixed_in_param", `SELECT * FROM fact_records WHERE fact_kind IN ('file', $1)`},
		{"in_subselect", `SELECT * FROM fact_records WHERE fact_kind IN (SELECT kind FROM wanted)`},
		{"line_comment", "-- AND fact_kind = 'file'\nSELECT * FROM fact_records WHERE scope_id = $1"},
		{"block_comment", `/* fact_kind = 'file' */ SELECT * FROM fact_records WHERE scope_id = $1`},
		{"insert_no_from", `INSERT INTO fact_records (scope_id, fact_kind) VALUES ($1, 'file')`},
		{"partition_leaf", `SELECT * FROM fact_records_code WHERE fact_kind = 'file'`},
		{"create_index", `CREATE INDEX idx ON fact_records (scope_id) WHERE fact_kind = 'file'`},
		{"no_fixed_kind", `SELECT * FROM fact_records WHERE scope_id = $1`},
		{"other_table_only", `SELECT * FROM other_table WHERE fact_kind = 'file'`},
		{"writer_function", `INSERT INTO fact_records (fact_id, domain_family) VALUES ($1, fact_domain_family($4))`},
		{"case_when_eq", `SELECT CASE WHEN fact_kind = 'file' THEN 'files' ELSE 'other' END FROM fact_records WHERE scope_id = $1`},
		{"case_when_qualified_in", `SELECT CASE WHEN f.fact_kind IN ('file', 'repository') THEN 1 ELSE 0 END FROM fact_records AS f`},
		{"sprintf_eq", `SELECT * FROM fact_records AS f WHERE f.fact_kind = '%s'`},
		{"sprintf_in", `SELECT * FROM fact_records AS f WHERE f.fact_kind IN ('%s', '%s')`},
		{"mixed_sprintf_in", `SELECT * FROM fact_records AS f WHERE f.fact_kind IN ('file', '%s')`},
		{"domain_family_any", `SELECT * FROM fact_records AS f WHERE f.fact_kind = 'file' AND f.domain_family = ANY($1::text[])`},
		{"pruned_lateral_outer_alias", `SELECT fact.fact_id FROM scopes JOIN LATERAL (SELECT f.fact_id, f.fact_kind FROM fact_records AS f WHERE f.domain_family = 'code') AS fact ON true WHERE fact.fact_kind IN ('file', 'content')`},
		{"select_bool_projection_no_where", `SELECT (fr.fact_kind = 'content_entity' AND fr.is_tombstone = FALSE) FROM fact_records AS fr LIMIT $1`},
		{"aggregate_filter_clause", `SELECT COUNT(*), COUNT(*) FILTER (WHERE fact_kind = 'file') FROM fact_records WHERE scope_id = $1`},
	}
	for _, tc := range cleanCases {
		lit := goStringLiteral{file: "clean.go", line: 1, value: tc.sql}
		counts, sites := scanFactRecordsDomainFamilyInLiterals([]goStringLiteral{lit})
		if len(counts) != 0 || len(sites) != 0 {
			t.Errorf("clean case %s: unexpected matches counts=%v sites=%v", tc.name, counts, sites)
		}
	}
}

// TestFactRecordsDomainFamilyGoFolding proves that package-level const,
// immutable package-level var, and immutable local string concatenations are
// folded and caught without double-counting, while pruned queries, Go comments,
// and _test.go files stay ignored.
func TestFactRecordsDomainFamilyGoFolding(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	pkgDir := filepath.Join(root, "go", "internal", "sample")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatalf("mkdir sample: %v", err)
	}
	prodSrc := `package sample

// SELECT * FROM fact_records WHERE fact_kind = 'file' (Go comment must not match)
const queryPrefix = "SELECT * FROM fact_records AS f WHERE f.fact_kind = "
var varPrefix = "SELECT * FROM fact_records WHERE fact_kind = "
const prunedQuery = "SELECT * FROM fact_records AS f WHERE f.fact_kind = 'file' AND f.domain_family = 'code'"

func queryConst() string {
	return queryPrefix + "'file'"
}

func queryVar() string {
	return varPrefix + "'repository'"
}

func queryLocal() string {
	p := "DELETE FROM fact_records AS fact WHERE fact.fact_kind = "
	return p + "'reducer_x'"
}

func queryPruned() string {
	return prunedQuery
}
`
	testSrc := `package sample

const ignoredInTests = "SELECT * FROM fact_records WHERE fact_kind = 'file'"
`
	if err := os.WriteFile(filepath.Join(pkgDir, "sample.go"), []byte(prodSrc), 0o600); err != nil {
		t.Fatalf("write sample.go: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "sample_test.go"), []byte(testSrc), 0o600); err != nil {
		t.Fatalf("write sample_test.go: %v", err)
	}

	literals := collectGoStringLiterals(t, root, filepath.Join(root, "go"))
	counts, sites := scanFactRecordsDomainFamilyInLiterals(literals)
	wantFile := "go/internal/sample/sample.go"
	if len(counts) != 1 || counts[wantFile] != 3 {
		t.Fatalf("folded scan counts = %v (sites=%v), want map[%s:3]", counts, sites, wantFile)
	}
	if !strings.Contains(sites[0], wantFile+":"+strconv.Itoa(9)) {
		t.Fatalf("first folded site = %q, want %s:9", sites[0], wantFile)
	}
	if violations := evaluateAllowlistRatchet(counts, map[string]int{}); len(violations) != 1 {
		t.Fatalf("empty allowlist violations = %v, want 1", violations)
	}
}
