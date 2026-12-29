// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factimpact

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

// migrationIndexStatement returns the CREATE INDEX statement that creates
// name in the embedded migrations, whitespace-collapsed.
func migrationIndexStatement(t *testing.T, name string) string {
	t.Helper()
	stmt, ok := migrationIndexStatementIfPresent(t, name)
	if !ok {
		t.Fatalf("migrations create %s 0 times, want 1", name)
	}
	return stmt
}

// migrationIndexStatementIfPresent is migrationIndexStatement for anchors
// whose index may have been dropped before the v1 baseline: Wave 2A
// squashed the migrations, so only indexes present in the final schema
// can be pinned; an absent anchor is reported as ok=false and skipped.
func migrationIndexStatementIfPresent(t *testing.T, name string) (string, bool) {
	t.Helper()
	pattern := regexp.MustCompile(`(?is)CREATE\s+(?:UNIQUE\s+)?INDEX\s+(?:CONCURRENTLY\s+)?IF\s+NOT\s+EXISTS\s+` + name + `\b[^;]*;`)
	var found []string
	for _, definition := range migrations.BootstrapDefinitions() {
		found = append(found, pattern.FindAllString(definition.SQL, -1)...)
	}
	if len(found) == 0 {
		return "", false
	}
	if len(found) != 1 {
		t.Fatalf("migrations create %s %d times, want 1", name, len(found))
	}
	return strings.Join(strings.Fields(found[0]), " "), true
}

// indexPredicateKinds parses the fact_kind list of an index predicate.
func indexPredicateKinds(t *testing.T, statement string) []string {
	t.Helper()
	at := strings.Index(statement, " WHERE ")
	if at < 0 {
		t.Fatalf("index statement has no predicate: %s", statement)
	}
	where := statement[at:]
	if match := regexp.MustCompile(`fact_kind IN \(([^)]*)\)`).FindStringSubmatch(where); match != nil {
		return regexp.MustCompile(`'([^']+)'`).FindAllString(match[1], -1)
	}
	if match := regexp.MustCompile(`(?i)fact_kind = ANY \(ARRAY\[([^\]]*)\]\)`).FindStringSubmatch(where); match != nil {
		return regexp.MustCompile(`'([^']+)'`).FindAllString(match[1], -1)
	}
	if match := regexp.MustCompile(`fact_kind = '([^']+)'`).FindStringSubmatch(where); match != nil {
		return []string{"'" + match[1] + "'"}
	}
	return nil
}

// TestBranchKindsAreProvableByAnchors pins ruling Addendum A: a partial index
// serves a branch only when the branch's literal kind list equals or is a
// subset of the index predicate's list, and every other conjunct of the
// predicate appears in the branch.
func TestBranchKindsAreProvableByAnchors(t *testing.T) {
	t.Parallel()

	for _, branch := range Branches() {
		for _, equivalent := range branch.EquivalentAnchors {
			equivalentStatement, ok := migrationIndexStatementIfPresent(t, equivalent)
			if !ok {
				continue // anchor dropped before the v1 baseline; nothing to pin
			}
			if branch.Shape == ShapeScope {
				if !strings.Contains(equivalentStatement, "(scope_id, generation_id,") {
					t.Errorf("%s: equivalent anchor %s must lead on (scope_id, generation_id)", branch.Name, equivalent)
				}
				continue
			}
			kinds := indexPredicateKinds(t, equivalentStatement)
			if branch.Shape != ShapeFullFilter || !slices.Equal(kinds, []string{"'" + branch.Kinds[0] + "'"}) {
				t.Errorf("%s: equivalent anchor %s must be partial on the bounded kind alone, got %v", branch.Name, equivalent, kinds)
			}
		}
		statement, ok := migrationIndexStatementIfPresent(t, branch.Anchor)
		if !ok {
			continue // anchor dropped before the v1 baseline; nothing to pin
		}
		if branch.Anchor == IndexScopeGeneration {
			// Unpartial (scope_id, generation_id, fact_kind, observed_at):
			// the resolved-scope probe binds all three leading columns.
			if branch.Shape != ShapeScope {
				t.Errorf("%s: only a resolved-scope probe may anchor on %s", branch.Name, branch.Anchor)
			}
			continue
		}
		if !strings.Contains(strings.ToLower(statement), "is_tombstone = false") || !strings.Contains(branch.SQL, "fact.is_tombstone = FALSE") {
			t.Errorf("%s: anchor %s or branch lacks the tombstone conjunct", branch.Name, branch.Anchor)
		}
		if branch.Shape == ShapeGuard {
			continue // proven by TestGuardPredicateMatchesIndex
		}
		indexKinds := indexPredicateKinds(t, statement)
		for _, kind := range branch.Kinds {
			if !slices.Contains(indexKinds, "'"+kind+"'") {
				t.Errorf("%s: kind %s is not in anchor %s predicate %v", branch.Name, kind, branch.Anchor, indexKinds)
			}
		}
		if branch.ProbeKey != "" && !strings.Contains(statement, "payload ->> '"+branch.ProbeKey+"'::text") {
			t.Errorf("%s: anchor %s does not lead on payload->>'%s': %s", branch.Name, branch.Anchor, branch.ProbeKey, statement)
		}
	}
}

// TestNewIndexStatementsMatchMigrations pins every generated #8880 index
// that survives in the v1 baseline: the baseline statement's fact_kind
// predicate kinds must equal the generated statement's. Indexes dropped
// before the baseline are skipped (nothing live to pin).
func TestNewIndexStatementsMatchMigrations(t *testing.T) {
	t.Parallel()

	for _, index := range NewIndexes() {
		stmt, ok := migrationIndexStatementIfPresent(t, index.Name)
		if !ok {
			continue
		}
		gotKinds := indexPredicateKinds(t, stmt)
		wantKinds := indexPredicateKinds(t, index.Statement)
		slices.Sort(gotKinds)
		slices.Sort(wantKinds)
		if !slices.Equal(gotKinds, wantKinds) {
			t.Errorf("%s (%s) predicate kinds drifted from generated statement: baseline %v, generated %v", index.Migration, index.Name, gotKinds, wantKinds)
		}
	}
}

// TestGuardPredicateMatchesIndex pins predicate implication by identical
// expression: the guard statement repeats the guard index predicate, and the
// JS/TS file branch repeats the JS/TS index language predicate.
func TestGuardPredicateMatchesIndex(t *testing.T) {
	t.Parallel()

	if guard, ok := migrationIndexStatementIfPresent(t, IndexSupplyChainImpactKeyGuard); ok {
		gotKinds := indexPredicateKinds(t, guard)
		wantKinds := indexPredicateKinds(t, "CREATE INDEX x ON fact_records (y) WHERE "+GuardPredicate())
		slices.Sort(gotKinds)
		slices.Sort(wantKinds)
		if !slices.Equal(gotKinds, wantKinds) {
			t.Fatalf("guard index predicate kinds drifted from GuardPredicate(): baseline %v, generated %v", gotKinds, wantKinds)
		}
	}
	if jsts, ok := migrationIndexStatementIfPresent(t, IndexJSTSReachabilityRepoFile); ok {
		// JSTSLanguagePredicate carries no fact_kind (language list only);
		// pin its literals in the baseline predicate instead.
		lowered := strings.ReplaceAll(strings.ToLower(jsts), "::text", "")
		for _, lang := range []string{"'javascript'", "'jsx'", "'typescript'", "'tsx'"} {
			if !strings.Contains(lowered, lang) {
				t.Fatalf("JS/TS index predicate missing language %s: %s", lang, jsts)
			}
		}
		if !strings.Contains(lowered, "parsed_file_data") {
			t.Fatalf("JS/TS index predicate missing parsed_file_data probe: %s", jsts)
		}
	}
	for _, branch := range Branches() {
		switch branch.Name {
		case "foreign_key_guard":
			if !strings.Contains(branch.SQL, GuardPredicate()) {
				t.Errorf("guard statement does not repeat GuardPredicate() verbatim")
			}
		case "file_repo_id", "file_scope":
			if !strings.Contains(branch.SQL, JSTSLanguagePredicate) {
				t.Errorf("%s does not repeat JSTSLanguagePredicate verbatim", branch.Name)
			}
		}
	}
}

// TestEveryRetiredCellIsServed is the exactness table behind the live
// differential: for every scanned kind and every retired arm that applies to
// it, some statement can return the row. Bounded kinds evaluate every arm;
// growth and file kinds serve each payload key by a key probe or the guard,
// and the scope-row arms by a resolved-scope probe.
func TestEveryRetiredCellIsServed(t *testing.T) {
	t.Parallel()

	for _, info := range Kinds() {
		probed := map[string]bool{}
		scoped, full := false, false
		for _, branch := range Branches() {
			if !slices.Contains(branch.Kinds, info.Kind) {
				continue
			}
			switch branch.Shape {
			case ShapeFullFilter:
				full = true
			case ShapeScope:
				scoped = true
			case ShapeKeyProbe:
				probed[branch.ProbeKey] = true
			}
		}
		if info.Class == ClassBounded {
			if !full {
				t.Errorf("bounded kind %s has no full-filter statement", info.Kind)
			}
			continue
		}
		omitted := OmittedKeys(info.Kind)
		for _, candidate := range retiredArms() {
			if !candidate.applies(info.Kind) {
				continue
			}
			switch {
			case candidate.key == "":
				if !scoped {
					t.Errorf("%s: scope arm has no resolved-scope probe", info.Kind)
				}
			case !probed[candidate.key] && !slices.Contains(omitted, candidate.key):
				t.Errorf("%s: arm on %s is neither probed nor guarded", info.Kind, candidate.key)
			}
		}
	}
	if got := KindsInRetiredOrder(); len(got) != 21 {
		t.Fatalf("scanned kinds = %d, want the retired 21", len(got))
	}
}

// TestExactlyOneBranchReturnsSuppressions pins the suppression-tail bound:
// one statement returns that kind, ordered and limited; no other statement
// carries a LIMIT, so core evidence is never bounded.
func TestExactlyOneBranchReturnsSuppressions(t *testing.T) {
	t.Parallel()

	var suppressionBranches []string
	for _, branch := range Branches() {
		returns := slices.Contains(branch.Kinds, KindSuppression) || strings.Contains(GuardPredicate(), KindSuppression) && branch.Shape == ShapeGuard
		if returns {
			suppressionBranches = append(suppressionBranches, branch.Name)
		}
		hasLimit := strings.Contains(branch.SQL, "\nLIMIT ")
		if hasLimit != branch.ReturnsSuppressions {
			t.Errorf("%s: LIMIT present = %v, ReturnsSuppressions = %v", branch.Name, hasLimit, branch.ReturnsSuppressions)
		}
	}
	if !slices.Equal(suppressionBranches, []string{"vulnerability_suppression"}) {
		t.Fatalf("branches that can return suppressions = %v, want only vulnerability_suppression", suppressionBranches)
	}
	for _, branch := range Branches() {
		if branch.ReturnsSuppressions && !strings.Contains(branch.SQL, "ORDER BY convert_to(fact.fact_id, 'UTF8')") {
			t.Fatalf("suppression branch must order by byte order before its LIMIT")
		}
	}
}

// TestBranchNamesAreClosedAndUnique pins the telemetry label set.
func TestBranchNamesAreClosedAndUnique(t *testing.T) {
	t.Parallel()

	seen := map[string]bool{}
	for _, branch := range Branches() {
		if seen[branch.Name] || !regexp.MustCompile(`^[a-z][a-z0-9_]*$`).MatchString(branch.Name) {
			t.Fatalf("branch name %q is duplicated or not a closed label", branch.Name)
		}
		seen[branch.Name] = true
		if len(branch.RunWhen) == 0 {
			t.Fatalf("branch %s has no inputs gating it", branch.Name)
		}
	}
}
