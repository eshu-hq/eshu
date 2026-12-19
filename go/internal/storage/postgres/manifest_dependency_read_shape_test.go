// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Fragments of the #9611 per-(package manager, name) probe. The planner
// ignores expression statistics on partial indexes, so a flat
// "= ANY($1)" / "= ANY($2)" read scanned the whole package-manager prefix
// on every page. Each requested pair now drives its own index probe.
const (
	manifestProbeManagers  = "FROM (SELECT DISTINCT manager FROM unnest($1::text[]) AS manager) AS requested_manager"
	manifestProbeNames     = "CROSS JOIN (SELECT DISTINCT name FROM unnest($2::text[]) AS name) AS requested_name"
	manifestProbeLateral   = "CROSS JOIN LATERAL ("
	manifestProbeManagerEq = "fact.payload->'entity_metadata'->>'package_manager' = requested_manager.manager"
	manifestProbeNameEq    = manifestDependencyEntityNameFold + " = requested_name.name"
	manifestProbeInnerTop  = "ORDER BY fact.observed_at ASC, fact.fact_id ASC\n    LIMIT $5\n) AS page"
	manifestProbeOuterTop  = "ORDER BY page.observed_at ASC, page.fact_id ASC\nLIMIT $5"
	manifestFlatManagerAny = "fact.payload->'entity_metadata'->>'package_manager' = ANY($1::text[])"
	manifestFlatNameAny    = manifestDependencyEntityNameFold + " = ANY($2::text[])"
)

// manifestNameProbeViolations returns every way one manifest query text
// (active or derived base) departs from the #9611 probe shape: one probe per
// text, both inputs de-duplicated, the probe's inner top-L matching the
// outer page, and no flat array match on the manager or the folded name.
//
// It compares whitespace-collapsed text, so the Maven-family branch's deeper
// indentation does not matter.
func manifestNameProbeViolations(raw string) []string {
	text := squashSQLSpace(raw)
	var violations []string
	for _, fragment := range []string{
		manifestProbeManagers, manifestProbeNames, manifestProbeLateral,
		manifestProbeManagerEq, manifestProbeNameEq, manifestProbeInnerTop,
	} {
		want := squashSQLSpace(fragment)
		if got := strings.Count(text, want); got != 1 {
			violations = append(violations, "want exactly one "+want)
		}
	}
	if !strings.Contains(text, squashSQLSpace(manifestProbeOuterTop)) {
		violations = append(violations, "missing the outer page "+manifestProbeOuterTop)
	}
	for _, flat := range []string{manifestFlatManagerAny, manifestFlatNameAny} {
		if strings.Contains(text, squashSQLSpace(flat)) {
			violations = append(violations, "keeps the flat array match "+flat)
		}
	}
	// The fact branch, with its active joins, must sit inside the probe:
	// a branch outside it would scan the manager prefix again.
	lateral := strings.Index(text, squashSQLSpace(manifestProbeLateral))
	inner := strings.Index(text, squashSQLSpace(manifestProbeInnerTop))
	branch := strings.Index(text, "FROM fact_records AS fact")
	if lateral < 0 || inner < 0 || branch < lateral || branch > inner {
		violations = append(violations, "the first fact branch is not inside the per-name probe")
	}
	return violations
}

// TestManifestDependencyQueriesProbeEachRequestedName pins the #9611 shape
// on both active texts and on the base text deriveDeltaOverlayBaseQuery
// derives from each, so the delta base pages get the same probe.
func TestManifestDependencyQueriesProbeEachRequestedName(t *testing.T) {
	t.Parallel()

	for name, active := range map[string]string{
		"plain":        listActivePackageManifestDependencyFactsQuery,
		"maven_family": listActivePackageManifestDependencyFactsWithSBTQuery,
	} {
		base, err := deriveDeltaOverlayBaseQuery(active, manifestDeltaOverlayScopeParam)
		if err != nil {
			t.Fatalf("%s: derive base: %v", name, err)
		}
		for kind, text := range map[string]string{"active": active, "base": base} {
			if violations := manifestNameProbeViolations(text); len(violations) > 0 {
				t.Errorf("%s %s text departs from the per-name probe:\n  %s", name, kind, strings.Join(violations, "\n  "))
			}
		}
		// The base swap must land inside the probe, beside the active
		// branch's own joins.
		flat := squashSQLSpace(base)
		inner := strings.Index(flat, squashSQLSpace(manifestProbeInnerTop))
		for _, swapped := range []string{deltaOverlayBaseJoin, "AND fact.generation_id = ANY($6::text[])"} {
			at := strings.Index(flat, squashSQLSpace(swapped))
			if at < strings.Index(flat, manifestProbeLateral) || at > inner {
				t.Errorf("%s base text: %q is not inside the per-name probe", name, swapped)
			}
		}
	}
}

// TestManifestNameProbeGuardFiresOnTheFlatShape is the seeded-violation pair:
// the guard must fire on the flat = ANY($2) name match the read used before
// #9611, on a missing inner limit, and stay quiet on the shipped texts.
func TestManifestNameProbeGuardFiresOnTheFlatShape(t *testing.T) {
	t.Parallel()

	shipped := listActivePackageManifestDependencyFactsQuery
	for name, seeded := range map[string]string{
		"flat name":        strings.Replace(shipped, manifestProbeNameEq, manifestFlatNameAny, 1),
		"flat manager":     strings.Replace(shipped, manifestProbeManagerEq, manifestFlatManagerAny, 1),
		"no inner limit":   strings.Replace(shipped, manifestProbeInnerTop, "ORDER BY fact.observed_at ASC, fact.fact_id ASC\n) AS page", 1),
		"names not unique": strings.Replace(shipped, "SELECT DISTINCT name", "SELECT name", 1),
	} {
		if len(manifestNameProbeViolations(seeded)) == 0 {
			t.Errorf("guard is quiet on the seeded %s violation", name)
		}
	}
	if violations := manifestNameProbeViolations(shipped); len(violations) > 0 {
		t.Errorf("guard fires on the shipped plain text: %v", violations)
	}
}

// squashSQLSpace collapses every whitespace run to one space.
func squashSQLSpace(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

const manifestDomainFamilyCodePredicate = "fact.domain_family = 'code'"

// splitTopLevelAND splits a SQL boolean expression on top-level (paren depth 0)
// AND tokens so a predicate wrapped in parentheses or weakened by a top-level
// OR cannot masquerade as a conjoined top-level predicate.
func splitTopLevelAND(expr string) ([]string, bool) {
	depth := 0
	inSingleQuote := false
	start := 0
	var parts []string
	hasTopLevelOR := false
	for i := 0; i < len(expr); i++ {
		ch := expr[i]
		if ch == '\'' {
			inSingleQuote = !inSingleQuote
			continue
		}
		if inSingleQuote {
			continue
		}
		switch ch {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 && strings.HasPrefix(expr[i:], " AND ") {
				parts = append(parts, strings.TrimSpace(expr[start:i]))
				i += len(" AND ") - 1
				start = i + 1
			} else if depth == 0 && strings.HasPrefix(expr[i:], " OR ") {
				hasTopLevelOR = true
			}
		}
	}
	parts = append(parts, strings.TrimSpace(expr[start:]))
	return parts, hasTopLevelOR
}

// manifestDomainFamilyCodeViolations checks that every FROM fact_records AS
// fact branch in raw carries exactly one top-level conjoined
// fact.domain_family = 'code' predicate inside its WHERE clause so PostgreSQL
// prunes the seven non-code partitions of fact_records at plan time (#13033).
func manifestDomainFamilyCodeViolations(raw string) []string {
	text := squashSQLSpace(raw)
	branches := strings.Split(text, "FROM fact_records AS fact")
	if len(branches) < 2 {
		return []string{"missing FROM fact_records AS fact branch"}
	}
	var violations []string
	for i, branch := range branches[1:] {
		whereIdx := strings.Index(branch, " WHERE ")
		if whereIdx < 0 {
			violations = append(violations, "branch missing WHERE clause")
			continue
		}
		whereBody := branch[whereIdx+len(" WHERE "):]
		if orderIdx := strings.Index(whereBody, " ORDER BY "); orderIdx >= 0 {
			whereBody = whereBody[:orderIdx]
		}
		if strings.Contains(whereBody, "domain_family IS NULL") {
			violations = append(violations, "branch "+string(rune('1'+i))+" weakens "+manifestDomainFamilyCodePredicate+" with IS NULL")
		}
		conjuncts, hasTopLevelOR := splitTopLevelAND(whereBody)
		if hasTopLevelOR {
			violations = append(violations, "branch "+string(rune('1'+i))+" has top-level OR in WHERE clause, weakening "+manifestDomainFamilyCodePredicate)
		}
		matches := 0
		for _, c := range conjuncts {
			if c == manifestDomainFamilyCodePredicate {
				matches++
			}
		}
		if matches != 1 {
			violations = append(violations, "branch "+string(rune('1'+i))+" has wrong count of top-level conjoined "+manifestDomainFamilyCodePredicate)
		}
	}
	return violations
}

// TestManifestDependencyQueriesPinDomainFamilyCode pins #13033 on all three
// active manifest-dependency read statements (including both branches of the
// Maven-family SBT union), their derived delta-overlay base texts, and their
// protected impact snapshot rewrites.
func TestManifestDependencyQueriesPinDomainFamilyCode(t *testing.T) {
	t.Parallel()

	protectedStore := FactStore{impactStaticSnapshot: true}
	for name, tc := range map[string]struct {
		query      string
		scopeParam int
		branches   int
	}{
		"plain": {
			query:      listActivePackageManifestDependencyFactsQuery,
			scopeParam: manifestDeltaOverlayScopeParam,
			branches:   1,
		},
		"maven_family": {
			query:      listActivePackageManifestDependencyFactsWithSBTQuery,
			scopeParam: manifestDeltaOverlayScopeParam,
			branches:   2,
		},
		"repository": {
			query:      listActiveRepositoryManifestDependencyFactsQuery,
			scopeParam: repositoryManifestDeltaOverlayScopeParam,
			branches:   1,
		},
	} {
		if got := countDeltaOverlayFactBranches(tc.query); got != tc.branches {
			t.Errorf("%s active: branch count = %d, want %d", name, got, tc.branches)
		}
		base, err := deriveDeltaOverlayBaseQuery(tc.query, tc.scopeParam)
		if err != nil {
			t.Fatalf("%s: derive base: %v", name, err)
		}
		if got := countDeltaOverlayFactBranches(base); got != tc.branches {
			t.Errorf("%s base: branch count = %d, want %d", name, got, tc.branches)
		}
		protectedActive, err := protectedStore.protectedImpactStaticFactSQL(tc.query)
		if err != nil {
			t.Fatalf("%s: protected active: %v", name, err)
		}
		protectedBase, err := protectedStore.protectedImpactStaticFactSQL(base)
		if err != nil {
			t.Fatalf("%s: protected base: %v", name, err)
		}
		for kind, text := range map[string]string{
			"active":           tc.query,
			"base":             base,
			"protected_active": protectedActive,
			"protected_base":   protectedBase,
		} {
			if violations := manifestDomainFamilyCodeViolations(text); len(violations) > 0 {
				t.Errorf("%s %s text violates domain_family='code' pruning:\n  %s", name, kind, strings.Join(violations, "\n  "))
			}
		}
	}
}

// TestManifestDomainFamilyCodeGuardFiresOnViolations is the seeded-violation
// negative pair for manifestDomainFamilyCodeViolations: dropping the predicate
// from any single branch (including either branch of the SBT union), picking a
// wrong family, or weakening with OR/IS NULL must fire the guard.
func TestManifestDomainFamilyCodeGuardFiresOnViolations(t *testing.T) {
	t.Parallel()

	stripFirst := func(sql string) string {
		return strings.Replace(sql, manifestDomainFamilyCodePredicate, "fact.is_tombstone = FALSE", 1)
	}
	stripLast := func(sql string) string {
		idx := strings.LastIndex(sql, manifestDomainFamilyCodePredicate)
		if idx < 0 {
			return sql
		}
		return sql[:idx] + "fact.is_tombstone = FALSE" + sql[idx+len(manifestDomainFamilyCodePredicate):]
	}

	for name, tc := range map[string]struct {
		orig   string
		seeded string
	}{
		"plain missing predicate": {
			orig:   listActivePackageManifestDependencyFactsQuery,
			seeded: stripFirst(listActivePackageManifestDependencyFactsQuery),
		},
		"repository missing predicate": {
			orig:   listActiveRepositoryManifestDependencyFactsQuery,
			seeded: stripFirst(listActiveRepositoryManifestDependencyFactsQuery),
		},
		"sbt branch 1 missing": {
			orig:   listActivePackageManifestDependencyFactsWithSBTQuery,
			seeded: stripFirst(listActivePackageManifestDependencyFactsWithSBTQuery),
		},
		"sbt branch 2 missing": {
			orig:   listActivePackageManifestDependencyFactsWithSBTQuery,
			seeded: stripLast(listActivePackageManifestDependencyFactsWithSBTQuery),
		},
		"wrong domain family": {
			orig:   listActivePackageManifestDependencyFactsQuery,
			seeded: strings.Replace(listActivePackageManifestDependencyFactsQuery, manifestDomainFamilyCodePredicate, "fact.domain_family = 'supply_chain'", 1),
		},
		"weakened with OR NULL": {
			orig:   listActivePackageManifestDependencyFactsQuery,
			seeded: strings.Replace(listActivePackageManifestDependencyFactsQuery, manifestDomainFamilyCodePredicate, "("+manifestDomainFamilyCodePredicate+" OR fact.domain_family IS NULL)", 1),
		},
		"weakened with parenthesized top-level OR": {
			orig: listActivePackageManifestDependencyFactsQuery,
			seeded: strings.Replace(
				listActivePackageManifestDependencyFactsQuery,
				"AND "+manifestDomainFamilyCodePredicate+"\n      AND fact.source_system = 'git'",
				"AND ("+manifestDomainFamilyCodePredicate+") OR (fact.source_system = 'git')",
				1,
			),
		},
		"no fact_records branch at all": {
			orig:   "",
			seeded: "SELECT 1",
		},
	} {
		if tc.seeded == tc.orig {
			t.Fatalf("seeded violation %q did not mutate shipped query", name)
		}
		if len(manifestDomainFamilyCodeViolations(tc.seeded)) == 0 {
			t.Errorf("domain_family guard is quiet on seeded violation %q", name)
		}
	}
}

func scopedManifestFakeRow(scopeID, factID string, observedAt time.Time) []any {
	return []any{
		factID,
		scopeID,
		"gen-" + scopeID,
		"content_entity",
		"content_entity:" + factID,
		"1.0.0",
		"git",
		int64(0),
		"unknown",
		"git",
		"content_entity:" + factID,
		"file:///repo/package.json",
		factID,
		observedAt,
		false,
		[]byte(`{"entity_type":"Variable","entity_name":"left-pad","entity_metadata":{"config_kind":"dependency","package_manager":"npm"}}`),
	}
}

func TestListActivePackageManifestDependencyFactsByScopesContract(t *testing.T) {
	t.Parallel()

	t.Run("nil database fails", func(t *testing.T) {
		t.Parallel()
		if _, err := (FactStore{}).ListActivePackageManifestDependencyFactsByScopes(context.Background(), []string{"scope-a"}); err == nil {
			t.Fatal("expected error for nil database")
		}
	})

	t.Run("empty or blank scopes short-circuit without querying", func(t *testing.T) {
		t.Parallel()
		db := &fakeExecQueryer{}
		got, err := NewFactStore(db).ListActivePackageManifestDependencyFactsByScopes(context.Background(), []string{"", "   "})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 0 || len(db.queries) != 0 {
			t.Fatalf("got %d rows and %d queries, want 0/0", len(got), len(db.queries))
		}
	})

	t.Run("deduplicates sorts paginates and merges multi-scope rows in order", func(t *testing.T) {
		t.Parallel()
		baseTime := time.Date(2026, time.May, 14, 10, 0, 0, 0, time.UTC)
		fullPage := make([][]any, 0, listFactsByKindPageSize)
		for i := range listFactsByKindPageSize {
			fullPage = append(fullPage, scopedManifestFakeRow("scope-a", manifestDependencyFakeRow(i)[0].(string), baseTime.Add(time.Duration(i+10)*time.Second)))
		}
		scopeAPage2 := [][]any{scopedManifestFakeRow("scope-a", "fact-dep-z-tail", baseTime.Add(time.Duration(listFactsByKindPageSize+20)*time.Second))}
		scopeBPage1 := [][]any{scopedManifestFakeRow("scope-b", "fact-dep-early", baseTime.Add(1*time.Second))}

		db := &fakeExecQueryer{
			queryResponses: []queueFakeRows{
				{rows: fullPage},
				{rows: scopeAPage2},
				{rows: scopeBPage1},
				{}, // deltaOverlayTargetsQuery
			},
		}
		got, err := NewFactStore(db).ListActivePackageManifestDependencyFactsByScopes(
			context.Background(),
			[]string{" scope-b ", "scope-a", "scope-b", ""},
		)
		if err != nil {
			t.Fatalf("ListActivePackageManifestDependencyFactsByScopes() error = %v", err)
		}
		if len(got) != listFactsByKindPageSize+2 {
			t.Fatalf("loaded = %d rows, want %d", len(got), listFactsByKindPageSize+2)
		}
		if got[0].FactID != "fact-dep-early" || got[len(got)-1].FactID != "fact-dep-z-tail" {
			t.Fatalf("order = [%s ... %s], want [fact-dep-early ... fact-dep-z-tail]", got[0].FactID, got[len(got)-1].FactID)
		}
		if len(db.queries) != 4 {
			t.Fatalf("query calls = %d, want 4", len(db.queries))
		}
		gotScopes := []any{db.queries[0].args[0], db.queries[1].args[0], db.queries[2].args[0]}
		if !reflect.DeepEqual(gotScopes, []any{"scope-a", "scope-a", "scope-b"}) {
			t.Fatalf("queried scopes = %#v, want [scope-a scope-a scope-b]", gotScopes)
		}
		for i := range 3 {
			call := db.queries[i]
			if !call.hasExecMode || call.execMode != pgx.QueryExecModeCacheDescribe {
				t.Fatalf("call %d execMode = %v (set %v), want QueryExecModeCacheDescribe", i, call.execMode, call.hasExecMode)
			}
			if call.args[4] != true {
				t.Fatalf("call %d includeDev = %v, want true", i, call.args[4])
			}
		}
		if db.queries[1].args[2] != fullPage[len(fullPage)-1][0] {
			t.Fatalf("page 2 cursor fact_id = %v, want %v", db.queries[1].args[2], fullPage[len(fullPage)-1][0])
		}
	})

	t.Run("active query error propagates", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("boom")
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{{err: boom}}}
		_, err := NewFactStore(db).ListActivePackageManifestDependencyFactsByScopes(context.Background(), []string{"scope-a"})
		if !errors.Is(err, boom) {
			t.Fatalf("error = %v, want %v", err, boom)
		}
	})

	t.Run("delta targets error propagates", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("delta-targets-boom")
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{{}, {err: boom}}}
		_, err := NewFactStore(db).ListActivePackageManifestDependencyFactsByScopes(context.Background(), []string{"scope-a"})
		if !errors.Is(err, boom) {
			t.Fatalf("error = %v, want %v", err, boom)
		}
	})

	t.Run("delta base scan skips blank-baseline scope and propagates base error", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("delta-base-boom")
		db := &fakeExecQueryer{
			queryResponses: []queueFakeRows{
				{}, // scope-a active
				{}, // scope-b active
				{rows: [][]any{
					{"scope-a", "gen-a-delta", "", "", `[]`},
					{"scope-b", "gen-b-delta", "c0", "c0", `["gen-b-base"]`},
					{"scope-foreign", "gen-f-delta", "c0", "c0", `["gen-f-base"]`},
				}},
				{err: boom}, // scope-b base query fails
			},
		}
		_, err := NewFactStore(db).ListActivePackageManifestDependencyFactsByScopes(context.Background(), []string{"scope-a", "scope-b"})
		if !errors.Is(err, boom) {
			t.Fatalf("error = %v, want %v", err, boom)
		}
		if len(db.queries) != 4 {
			t.Fatalf("query calls = %d, want 4 (2 active + deltaTargets + 1 base for scope-b only)", len(db.queries))
		}
		if got := db.queries[3].args[0]; got != "scope-b" {
			t.Fatalf("base query scope = %v, want scope-b (blank-baseline scope-a and foreign scope must be skipped)", got)
		}
	})
}
