// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"fmt"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
)

// identityFirstArms are the four identity probes the identity-first fence must
// hold, one per legacy identity disjunct, each as it appears after "AND ".
var identityFirstArms = []string{
	"$2 <> '' AND fact.fact_id = $2",
	"fact.finding_id = $2 AND fact.finding_id <> ''",
	"fact.canonical_key = $2 AND fact.canonical_key <> ''",
	"fact.canonical_key IN (SELECT identity_key.canonical_key FROM identity_keys AS identity_key)",
}

// identityFirstPlanColumns are the identity columns a supports node of the
// identity-first plan must carry as its Index Cond (the fact-id fetches pass
// on their own), for planShapeViolations.
var identityFirstPlanColumns = []string{"finding_id", "canonical_key"}

// identityFirstStatementViolations checks the identity-first statement against
// its shape contract (#11370) and returns every way it falls short (empty for
// the shipped statement): the identity drives a narrow MATERIALIZED fence of
// four sargable arms, selectors and authority stay filters, no finding row
// comes from the fact table, and nothing blocks between the fence and the
// second hit.
func identityFirstStatementViolations(query string) []string {
	var out []string
	identityStart := strings.Index(query, "identity_keys AS (")
	fenceStart := strings.Index(query, "key_supports AS MATERIALIZED (")
	fenceEnd := strings.Index(query, "first_hit AS MATERIALIZED (")
	streamEnd := strings.Index(query, "ambiguous_rows AS (")
	if identityStart < 0 || fenceStart < identityStart || fenceEnd < fenceStart || streamEnd < fenceEnd {
		return append(out, "the identity keys, the MATERIALIZED identity fence and the hits are out of order")
	}
	fence := query[fenceStart:fenceEnd]
	for _, arm := range identityFirstArms {
		if !strings.Contains(fence, "AND "+arm+"\n") {
			out = append(out, fmt.Sprintf("missing identity arm %q in the fence", arm))
		}
	}
	if got := strings.Count(fence, "FROM supply_chain_impact_finding_supports AS fact"); got != len(identityFirstArms) {
		out = append(out, fmt.Sprintf("the fence reads supports %d times, want one per identity arm (%d)", got, len(identityFirstArms)))
	}
	// Selectors are filters over the identity set, never a driving leg.
	for _, leg := range []string{"fact.package_id = $5 AND", "fact.repository_id = $6 AND", "fact.subject_digest = $7 AND", "fact.cve_id = $4 AND"} {
		if strings.Contains(fence, leg) {
			out = append(out, fmt.Sprintf("the fence drives from a selector (%q): the identity must drive", leg))
		}
	}
	if strings.Contains(fence, "fact.payload") || strings.Contains(fence, "source_confidence") {
		out = append(out, "the identity fence carries the payload: it must stay a narrow tuple")
	}
	if strings.Contains(fence, "ingestion_scopes") || strings.Contains(fence, "scanner_image_result_fact") {
		out = append(out, "the identity fence applies the per-candidate authority probes")
	}
	// The runtime-filter CTE reads its workload and service correlation facts
	// from fact_records, as every explain read does; no finding row may.
	for _, banned := range []string{"fact_records AS fact", "fact_records AS support", "operator_candidates", "operator_overrides AS"} {
		if strings.Contains(query, banned) {
			out = append(out, fmt.Sprintf("the statement reads %q: finding rows must come from the supports table", banned))
		}
	}
	stream := query[fenceStart:streamEnd]
	for _, blocking := range []string{"ORDER BY", "GROUP BY", "DISTINCT", "array_agg", "count(", "unnest("} {
		if strings.Contains(stream, blocking) {
			out = append(out, fmt.Sprintf("%q between the fence and the second hit blocks the early exit", blocking))
		}
	}
	if got := strings.Count(query, "LIMIT 1\n  ) AS authority"); got != 4 {
		out = append(out, fmt.Sprintf("%d LIMITed authority probes, want 4 (identity keys, first hit, second hit, best ranked copy)", got))
	}
	for _, kept := range []string{
		"fact.subject_digest = $7", "fact.package_id = $5", "fact.repository_id = $6",
		"generation.status = 'active'", "finding_association.finding_fact_id IS NULL",
		"fact.scope_id NOT LIKE 'image://derived/%'", "runtime_filter.filter_kind = 'service'",
		"WHERE '' <> ''",
	} {
		if !strings.Contains(query, kept) {
			out = append(out, fmt.Sprintf("lost %q", kept))
		}
	}
	for n := 1; n <= 19; n++ {
		token := fmt.Sprintf("$%d", n)
		found := false
		for _, at := range indexAll(query, token) {
			if next := at + len(token); next >= len(query) || query[next] < '0' || query[next] > '9' {
				found = true
				break
			}
		}
		if !found {
			out = append(out, "never references "+token)
		}
	}
	return out
}

func TestIdentityFirstStatementDrivesFromTheIdentity(t *testing.T) {
	t.Parallel()
	if violations := identityFirstStatementViolations(ExplainFindingIdentityFirstQuery); len(violations) != 0 {
		t.Fatalf("violations: %v", violations)
	}
}

// TestIdentityFirstShapeCheckRejectsSeededViolations plants each way the
// identity-first shape can be lost and requires the checker to name it.
func TestIdentityFirstShapeCheckRejectsSeededViolations(t *testing.T) {
	t.Parallel()
	shipped := ExplainFindingIdentityFirstQuery
	for name, tc := range map[string]struct {
		mutate func(string) string
		want   string
	}{
		"the canonical-key arm dropped": {func(q string) string {
			return strings.Replace(q, "AND fact.canonical_key = $2 AND fact.canonical_key <> ''\n", "AND FALSE\n", 1)
		}, "missing identity arm"},
		"a package driving leg": {func(q string) string {
			return strings.Replace(q, "AND fact.finding_id = $2 AND fact.finding_id <> ''\n", "AND fact.package_id = $5 AND fact.package_id <> ''\n", 1)
		}, "drives from a selector"},
		"the payload in the fence": {func(q string) string {
			return strings.Replace(q, "fact.fact_id, fact.canonical_key, fact.scope_id,", "fact.payload, fact.fact_id, fact.canonical_key, fact.scope_id,", 1)
		}, "carries the payload"},
		"a fact-table read": {func(q string) string {
			return strings.Replace(q, "JOIN supply_chain_impact_finding_supports AS support ON support.fact_id = best_copy.fact_id",
				"JOIN fact_records AS support ON support.fact_id = best_copy.fact_id", 1)
		}, "finding rows must come from the supports table"},
		"a blocking sort in the fence": {func(q string) string {
			return strings.Replace(q, "AND fact.finding_id = $2 AND fact.finding_id <> ''\n", "AND fact.finding_id = $2 AND fact.finding_id <> ''\n    ORDER BY fact.fact_id\n", 1)
		}, "blocks the early exit"},
		"an authority probe dropped": {func(q string) string {
			return strings.Replace(q, "LIMIT 1\n  ) AS authority", ") AS authority", 1)
		}, "LIMITed authority probes"},
		"the runtime filter dropped": {func(q string) string {
			return strings.ReplaceAll(q, "runtime_filter.filter_kind = 'service'", "runtime_filter.filter_kind = 'none'")
		}, "lost"},
	} {
		mutated := tc.mutate(shipped)
		if mutated == shipped {
			t.Fatalf("%s: the seeded violation changed nothing", name)
		}
		violations := strings.Join(identityFirstStatementViolations(mutated), "\n")
		if !strings.Contains(violations, tc.want) {
			t.Fatalf("%s: violations = %q, want one containing %q", name, violations, tc.want)
		}
	}
}

// TestIdentityFirstPlanShapeCheckerUsesTheIdentityColumns proves the plan-shape
// rule the live test applies to the identity-first plan: every supports node is
// a fact-id fetch or carries a finding id or canonical key as its Index Cond.
// A sequential scan, and a full index scan that carries the identity only as a
// Filter, both fail.
func TestIdentityFirstPlanShapeCheckerUsesTheIdentityColumns(t *testing.T) {
	t.Parallel()
	good := `
 Limit  (cost=1.0..2.0 rows=2 width=8)
   CTE key_supports
     ->  Append  (cost=0.4..9.0 rows=4 width=1)
           ->  Index Scan using supply_chain_impact_finding_supports_pkey on supply_chain_impact_finding_supports fact  (cost=0.4..2.0 rows=1 width=1)
                 Index Cond: (fact_id = $2)
           ->  Index Scan using supply_chain_impact_finding_supports_finding_idx on supply_chain_impact_finding_supports fact_1  (cost=0.4..2.0 rows=1 width=1)
                 Index Cond: (finding_id = $2)
           ->  Index Scan using supply_chain_impact_finding_supports_canonical_key_idx on supply_chain_impact_finding_supports fact_2  (cost=0.4..2.0 rows=1 width=1)
                 Index Cond: (canonical_key = $2)
`
	if v := planShapeViolations(good, identityFirstPlanColumns...); len(v) != 0 {
		t.Fatalf("violations on an identity-first plan: %v", v)
	}
	seq := `
           ->  Seq Scan on supply_chain_impact_finding_supports fact_2  (cost=0..9 rows=1 width=1)
                 Filter: (canonical_key = $2)
`
	if v := planShapeViolations(seq, identityFirstPlanColumns...); !strings.Contains(strings.Join(v, "\n"), "Seq Scan") {
		t.Fatalf("violations = %v, want the sequential scan of the canonical-key arm reported", v)
	}
	filterOnly := `
           ->  Index Scan using supply_chain_impact_finding_supports_package_idx on supply_chain_impact_finding_supports fact_2  (cost=0..9 rows=1 width=1)
                 Index Cond: (package_id = $5)
                 Filter: (canonical_key = $2)
`
	if v := planShapeViolations(filterOnly, identityFirstPlanColumns...); !strings.Contains(strings.Join(v, "\n"), "only as a Filter") {
		t.Fatalf("violations = %v, want the identity-only-as-Filter node reported", v)
	}
}

// TestGateOnExplainNeverReadsFindingFactsForAReachableCall walks every filter
// shape the explain handler accepts (HasBoundedScope) under each grant shape
// with the winners gate on, and requires that no statement the route picks
// reads finding rows from fact_records: those rows are frozen by the finding
// write stop (migration 358), so a gate-on explain must answer from the
// supports table behind the readiness probe or refuse. Before #11370 a finding
// id with a package, repository or subject digest and no CVE or advisory read
// the legacy fact statement here.
func TestGateOnExplainNeverReadsFindingFactsForAReachableCall(t *testing.T) {
	t.Parallel()
	store := PostgresFindingStore{ReadFromWinners: true}
	fields := []func(*packet.ExplanationFilter){
		func(f *packet.ExplanationFilter) { f.FindingID = "finding:a" },
		func(f *packet.ExplanationFilter) { f.CVEID = "CVE-2026-1" },
		func(f *packet.ExplanationFilter) { f.AdvisoryID = "GHSA-1" },
		func(f *packet.ExplanationFilter) { f.PackageID = "pkg:npm/p" },
		func(f *packet.ExplanationFilter) { f.RepositoryID = "repository:a" },
		func(f *packet.ExplanationFilter) { f.SubjectDigest = "sha256:x" },
		func(f *packet.ExplanationFilter) { f.ImageRef = "registry.example/a:1" },
		func(f *packet.ExplanationFilter) { f.WorkloadID = "workload:a" },
		func(f *packet.ExplanationFilter) { f.ServiceID = "service:a" },
	}
	grants := map[string]func(*packet.ExplanationFilter){
		"ungranted":  func(*packet.ExplanationFilter) {},
		"repository": func(f *packet.ExplanationFilter) { f.AllowedRepositoryIDs = []string{"repository:a"} },
		"scope":      func(f *packet.ExplanationFilter) { f.AllowedScopeIDs = []string{"scope:a"} },
	}
	reachable := 0
	for mask := 0; mask < 1<<len(fields); mask++ {
		for grantName, grant := range grants {
			var filter packet.ExplanationFilter
			for bit, set := range fields {
				if mask&(1<<bit) != 0 {
					set(&filter)
				}
			}
			grant(&filter)
			if !filter.HasBoundedScope() {
				continue
			}
			reachable++
			route := store.explainRoute(filter)
			if !route.supports {
				t.Fatalf("%s %+v: a gate-on explain skips the supports readiness probe", grantName, filter)
			}
			for lookup, statement := range map[string]string{"public id": route.publicID, "selector": route.selector} {
				if strings.Contains(statement, "FROM fact_records AS fact") {
					t.Fatalf("%s %+v: the %s lookup (route %s/%s) reads finding facts", grantName, filter, lookup, route.publicIDRoute, route.selectorRoute)
				}
			}
			if route.publicIDRoute == RouteLegacy || route.selectorRoute == RouteLegacy {
				t.Fatalf("%s %+v: a gate-on explain counts the legacy route", grantName, filter)
			}
		}
	}
	if reachable == 0 {
		t.Fatal("the matrix reached no explain call: it is vacuous")
	}
}
