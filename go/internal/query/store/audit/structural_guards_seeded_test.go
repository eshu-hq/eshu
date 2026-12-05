// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// Seeded pairs for G1, G2, G3, the exercised-pin guard and the choke-point
// guard: each plants one failure on a clean fixture.

const plantedStore = "planted.store.read"

// plantedFixture is a clean world: a catalog capability answered by a
// structural entry and a store capability that reads a real table.
func plantedFixture() (map[string][]string, []audit.StructuralAnswer, map[string]audit.Used) {
	catalog := audit.Classify(audit.Statement{SQL: catalogMatchShape, Args: []any{"repository:r"}})
	table := audit.Classify(audit.Statement{SQL: "SELECT 1 FROM collector_instances JOIN scope_generations USING (scope_id)"})
	declared := map[string][]string{
		plantedCapability: {"read_table:ingestion_scopes"},
		plantedStore:      {"read_table:collector_instances"},
	}
	return declared, []audit.StructuralAnswer{plantedEntry}, map[string]audit.Used{plantedCapability: catalog, plantedStore: table}
}

func containsProblem(problems []string, fragment string) bool {
	return slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, fragment) })
}

func TestNoAnswerGuardCatchesAStructuralOnlyCapability(t *testing.T) {
	t.Parallel()
	declared, entries, used := plantedFixture()
	if got := noAnswerProblems(declared, nil, entries, used); len(got) != 0 {
		t.Fatalf("GREEN: the clean fixture failed G1: %v", got)
	}
	// RED: without its entry the catalog capability classifies to no store.
	if got := noAnswerProblems(declared, nil, nil, used); !containsProblem(got, plantedCapability+": every probe classifies to no store") {
		t.Errorf("RED: G1 passed a structural-only capability with no entry: %v", got)
	}
	// A [status_fixed] capability reads nothing by design and is exempt, but
	// only when a no-store probe drives it and holds it to zero reads.
	declared[plantedCapability] = []string{statusFixed}
	if got := noAnswerProblems(declared, map[string]bool{plantedCapability: true}, nil, used); len(got) != 0 {
		t.Errorf("G1 failed a no-store-probed status_fixed capability: %v", got)
	}
	if got := noAnswerProblems(declared, nil, nil, used); !containsProblem(got, plantedCapability+": every probe classifies to no store") {
		t.Errorf("RED: G1 passed a status_fixed capability no no-store probe drives: %v", got)
	}
}

func TestStructuralAnswerGuardsCatchEachPlantedFailure(t *testing.T) {
	t.Parallel()
	declared, entries, used := plantedFixture()
	if got := structuralAnswerProblems(entries, declared, nil, used); len(got) != 0 {
		t.Fatalf("GREEN: the clean fixture failed G2/G3: %v", got)
	}
	plant := func(capability, table, reason string) []audit.StructuralAnswer {
		return append(slices.Clone(entries), audit.NewStructuralAnswer(capability, table, reason))
	}
	for name, tc := range map[string]struct {
		entries  []audit.StructuralAnswer
		waived   map[string]bool
		declared map[string][]string
		want     string
	}{
		"G2 no reason":             {entries: plant(plantedStore, "scope_generations", " "), want: "has no reason"},
		"G2 not in the matrix":     {entries: plant("planted.absent", "ingestion_scopes", "r"), want: "not in the matrix"},
		"G2 waived":                {entries: entries, waived: map[string]bool{plantedCapability: true}, want: "is waived"},
		"G2 unprobed":              {entries: entries, declared: map[string][]string{"planted.unprobed": {"read_table:ingestion_scopes"}}, want: "no probe drives"},
		"G2 table not structural":  {entries: plant(plantedStore, "collector_instances", "r"), want: "is not structural"},
		"G2 table never read":      {entries: plant(plantedCapability, "scope_generations", "r"), want: "no probe of the capability reads the table"},
		"G3 entry without a token": {entries: plant(plantedStore, "scope_generations", "r"), want: "does not declare read_table:scope_generations"},
		"G3 token without an entry": {entries: entries, declared: map[string][]string{
			plantedStore: {"read_table:collector_instances", "read_table:scope_generations"},
		}, want: "declares read_table:scope_generations, a structural table, with no structuralAnswers entry"},
	} {
		world := map[string][]string{}
		for capability, stores := range declared {
			world[capability] = stores
		}
		for capability, stores := range tc.declared {
			world[capability] = stores
		}
		if name == "G2 unprobed" {
			tc.entries = plant("planted.unprobed", "ingestion_scopes", "r")
		}
		if got := structuralAnswerProblems(tc.entries, world, tc.waived, used); !containsProblem(got, tc.want) {
			t.Errorf("RED %s: want a problem containing %q, got %v", name, tc.want, got)
		}
	}
}

func TestMutationPinGuardCatchesAnUnexercisedPin(t *testing.T) {
	t.Parallel()
	statements := []canaryStatement{{"planted", claimShape, nil}}
	if got := mutationPinProblems(statements, []audit.MutationWrite{claimPin}); len(got) != 0 {
		t.Fatalf("GREEN: an exercised pin failed: %v", got)
	}
	stale := audit.NewMutationWrite("INSERT INTO runtime_ingester_control", "runtime_ingester_control", "planted")
	if got := mutationPinProblems(statements, []audit.MutationWrite{claimPin, stale}); !containsProblem(got, "is no longer exercised") {
		t.Errorf("RED: an unexercised pin passed: %v", got)
	}
	reasonless := audit.NewMutationWrite(claimPin.Statement(), claimPin.Target(), "")
	if got := mutationPinProblems(statements, []audit.MutationWrite{reasonless}); !containsProblem(got, "has no reason") {
		t.Errorf("RED: a pin with no reason passed: %v", got)
	}
}

func TestChokePointGuardCatchesABypassingComparison(t *testing.T) {
	t.Parallel()
	const source = `package planted
func f() {
	_ = audit.Undeclared([]string{"graph"}, used)
	_ = audit.Undeclared(nil, used)
	_ = audit.UndeclaredFor(c, declared[c], used)
	_ = audit.Undeclared(declared[c], used)
	_ = audit.Undeclared(stores, used)
	declared := declaredStores(t)[c]
	_ = audit.Undeclared(declared, used)
	_ = audit.Undeclared(correction.after, used)
}`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "planted_test.go", source, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := declarationComparisonProblems(fset, map[string]*ast.File{"planted_test.go": file})
	want := []string{"planted_test.go:6", "planted_test.go:7", "planted_test.go:9", "planted_test.go:10"}
	if len(got) != len(want) {
		t.Fatalf("want exactly the %d bypassing calls (lines 6, 7, 9 and 10) flagged, got %v", len(want), got)
	}
	for i, line := range want {
		if !strings.Contains(got[i], line+":") {
			t.Errorf("flag %d = %q, want %s", i, got[i], line)
		}
	}
}

// TestAuditCatchesTheCatalogLookupDeclaration is the seeded pair for
// operator.repository_catalog.lookup on the production handlers. Before the
// ruling the matrix declared [fact_records_reducer] and the classifier dropped
// ingestion_scopes, so the probes could not fail. With the structural answer
// they read exactly read_table:ingestion_scopes (the catalog match) and
// read_table:admin_replay_requests (the keyed claim's ledger read): the old
// declaration fails on both, and the matrix passes. The exact set fails if the
// entry and the token are deleted together.
//
// Since #7766 the retirement mark inserts with ON CONFLICT DO NOTHING and,
// when the insert writes nothing, reads the repository's open tombstone row
// to resume it or refuse a different key. The retirement hit probe reaches
// that read (recordingDB answers the insert with no row), so the probes also
// read read_table:repository_retirements. The declaration before #7766,
// [ingestion_scopes, admin_replay_requests], fails on it alone.
func TestAuditCatchesTheCatalogLookupDeclaration(t *testing.T) {
	used := probedOnce().used[catalogLookupCapability]
	promoted := audit.PromoteStructural(catalogLookupCapability, used)
	want := []string{"read_table:admin_replay_requests", "read_table:ingestion_scopes", "read_table:repository_retirements"}
	if got := storeSet(promoted); !slices.Equal(got, want) {
		t.Errorf("the catalog lookup probes read %v, want exactly %v", got, want)
	}
	if len(promoted.Unresolved) != 0 {
		t.Errorf("the catalog lookup probes have unresolved reads: %v", promoted.Unresolved)
	}
	red := map[string]bool{}
	for _, violation := range audit.UndeclaredFor(catalogLookupCapability, []string{audit.StoreFactRecordsReducer}, used) {
		red[violation.Store] = true
	}
	for _, store := range want {
		if !red[store] {
			t.Errorf("RED: the old declaration [fact_records_reducer] did not fail on %s; got %v", store, red)
		}
	}
	beforeMark := []string{"read_table:ingestion_scopes", "read_table:admin_replay_requests"}
	var markRed []string
	for _, violation := range audit.UndeclaredFor(catalogLookupCapability, beforeMark, used) {
		markRed = append(markRed, violation.Store)
	}
	if !slices.Equal(markRed, []string{"read_table:repository_retirements"}) {
		t.Errorf("RED: the declaration %v failed on %v, want only read_table:repository_retirements", beforeMark, markRed)
	}
	if got := audit.UndeclaredFor(catalogLookupCapability, declaredStores(t)[catalogLookupCapability], used); len(got) != 0 {
		t.Errorf("GREEN: the matrix declaration fails: %v", got)
	}
	if bare := audit.PromoteStructuralWith(nil, catalogLookupCapability, used); slices.Contains(storeSet(bare), "read_table:ingestion_scopes") {
		t.Errorf("ingestion_scopes reached the store set without the entry: %v", storeSet(bare))
	}
}

// TestAuditCatchesTheGenerationLifecycleScopeAnswer is the seeded pair for the
// (freshness.generation_lifecycle, ingestion_scopes) structural answer. The
// drilldown returns each generation's scope_kind, source_system,
// collector_kind, current active generation id and is_active from the
// ingestion_scopes row it joins, as freshness.changed_since reports its
// resolved scope. RED: the declaration without read_table:ingestion_scopes
// fails on the promoted read. GREEN: the matrix passes, and without the entry
// the table never reaches the store set.
func TestAuditCatchesTheGenerationLifecycleScopeAnswer(t *testing.T) {
	const capability = "freshness.generation_lifecycle"
	const token = audit.ReadTablePrefix + "ingestion_scopes"
	used := probedOnce().used[capability]
	if used.Structural["ingestion_scopes"] == "" {
		t.Fatalf("no %s probe reads ingestion_scopes: structural reads %v", capability, used.Structural)
	}
	declared := declaredStores(t)[capability]
	old := slices.DeleteFunc(slices.Clone(declared), func(store string) bool { return store == token })
	if !slices.ContainsFunc(audit.UndeclaredFor(capability, old, used), func(v audit.Violation) bool { return v.Store == token }) {
		t.Errorf("RED: the declaration %v without %s did not fail on it", old, token)
	}
	if got := audit.UndeclaredFor(capability, declared, used); len(got) != 0 {
		t.Errorf("GREEN: the matrix declaration %v fails: %v", declared, got)
	}
	if bare := audit.PromoteStructuralWith(nil, capability, used); slices.Contains(storeSet(bare), token) {
		t.Errorf("ingestion_scopes reached the store set without the entry: %v", storeSet(bare))
	}
}
