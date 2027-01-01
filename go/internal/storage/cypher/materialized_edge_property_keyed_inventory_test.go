// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cypher

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// propertyKeyedMergeTypePattern finds a relationship-MERGE property map in
// MERGE-pattern edge-bracket position (`-[var:TYPE {`), capturing TYPE. It is
// deliberately a separate regex from identityMergePropertyOpen
// (edge/materialized/families_test.go), which has no capture group because
// its caller already knows the type it is checking; this scan does not, so
// it needs one.
//
// TYPE matches either a literal uppercase relationship type (DECLARES_CODEOWNER)
// or a bare "%s" fmt verb: several writers build their Cypher with
// fmt.Sprintf and substitute the relationship type at runtime
// (buildLabelScopedInheritanceCypher, buildLabelScopedSQLRelationshipCypher,
// and the various single-type-per-call writers under
// azure_cloud_resource_edge_writer.go and siblings all use `[rel:%s]->`).
// None of those templates carries a property map today, so the "%s" branch
// is expected to match nothing in the current package -- it exists so that
// if one of them ever grows a property-keyed MERGE, the scan counts it under
// the "%s" key instead of silently missing it the way a literal-type-only
// pattern would (a literal-only pattern cannot match "%s" at all, since it
// starts with "%%", not [A-Z]).
//
// The regex alone matches any `-[var:TYPE {` in any clause; the scan keeps only
// the occurrences whose enclosing clause is MERGE (countPropertyKeyedMergeTypes),
// so a MATCH that re-reads an edge by its identity property is not an identity.
//
// The relationship variable before the colon is OPTIONAL
// ((?:[A-Za-z_][A-Za-z0-9_]*)?): Cypher allows an anonymous relationship
// pattern, `-[:TYPE {prop: x}]->`, with no bound variable at all, and every
// production MERGE in this package happens to name one today, but nothing
// stops a future writer from omitting it. A pattern that required a variable
// name would silently miss a property-keyed anonymous MERGE the same way
// the pre-fix pattern silently missed a "%s"-typed one (see
// TestPropertyKeyedRelationshipMergesMatchKnownAllowList's doc comment).
var propertyKeyedMergeTypePattern = regexp.MustCompile(`-\[\s*(?:[A-Za-z_][A-Za-z0-9_]*)?\s*:\s*(%s|[A-Z][A-Z0-9_]*)\s*\{`)

// TestPropertyKeyedRelationshipMergesMatchKnownAllowList closes a gap
// TestSingleTypeFamilyIdentityMatchesWriteCypher cannot: that guard only
// iterates singleTypeMaterializedEdgeFamilies, so it never looks at the four
// multi-type families in materializedEdgeIdentityByFamily (repo_dependency,
// code_calls, sql_relationships, inheritance_edges) or at the five direct-materialization
// writers those families' registries never enumerate at all (DERIVED_FROM,
// TAINT_FLOWS_TO, PUBLISHES x2, BUILT_FROM). Nothing would catch someone
// folding a property into CALLS, QUERIES_TABLE, INHERITS, or DEPENDS_ON —
// the exact silent-collapse bug this precursor exists to prevent — because
// those types are never checked against source at all.
//
// This test scans every non-test .go file directly in this package directory
// plus the edge/writer and canonical/node leaf directories for a
// relationship-MERGE property map (`-[var:TYPE {...}]`) and asserts the
// total inventory, by relationship type, equals a fixed nine-occurrence
// allow-list: the two gated identities (DECLARES_CODEOWNER, PINS_SUBMODULE,
// already proven by TestSingleTypeFamilyIdentityMatchesWriteCypher), two
// shared RUNS_ON templates, plus the five out-of-scope writers. It fails the
// moment a tenth or otherwise unexpected occurrence
// appears anywhere in the package — whether that is a genuinely new
// property-keyed type or an unexpected third occurrence of an
// already-allow-listed one (PUBLISHES already has two legitimate templates,
// one per target label, so a third would be exactly the kind of drift this
// count-based check catches that a type-only set would miss).
//
// AST-based, not a raw-text scan: every *ast.BasicLit STRING node in the
// file is inspected, wherever it appears — a const/var declaration, a
// fmt.Sprintf call argument (the label-scoped code-call, SQL, and
// inheritance templates build their Cypher this way), or anywhere else a
// string literal can occur — so a doc comment that quotes example Cypher can
// never be mistaken for a production template: comments are never part of
// the AST's expression tree at all, unlike a raw-text scan, which would need
// exclusion logic to tell the two apart. An earlier version of this scan
// filtered to *ast.ValueSpec values only, which is a strict subset of "every
// string literal" and missed every Sprintf-built template — three of the
// four multi-type families this test exists to cover build their Cypher that
// way (code_calls, sql_relationships, inheritance_edges).
func TestPropertyKeyedRelationshipMergesMatchKnownAllowList(t *testing.T) {
	t.Parallel()

	want := map[string]int{
		"AFFECTED_BY":        1, // edge/writer/advisory/group.go -- registered (advisory_group row), package_id is the edge identity.
		"DECLARES_CODEOWNER": 1, // canonical/node/codeowners_edges.go (retained legacy template; production writes run via generic.GenericEdgeWriter for rule pack codeowners_ownership, pinned in edge/materialized/single_type_families.go and rulepack.TestBundledRulePackPropertyKeyedEdgeInventory).
		"PINS_SUBMODULE":     1, // canonical/node/submodule_edges.go -- gated, covered above.
		"TAINT_FLOWS_TO":     1, // edge/writer/code/evidence/interproc.go -- outside the registry scope.
		"DERIVED_FROM":       1, // edge/writer/provenance/derived_from.go -- registered (derived_from row), identity held, not asserted here.
		"PUBLISHES":          2, // edge/writer/provenance/writer.go -- Package + PackageVersion targets; registered (publishes row).
		"BUILT_FROM":         1, // edge/writer/provenance/writer.go -- registered (built_from row), identity held, not asserted here.
		"RUNS_ON":            2, // canonical.go + canonical/node/relationships_edges.go -- shared deterministic identity.
		"DEPENDS_ON":         2, // canonical.go -- workload dependency single-row and batched templates.
	}

	got := scanPropertyKeyedRelationshipMergeTypes(t)

	if !reflect.DeepEqual(got, want) {
		t.Errorf("property-keyed relationship MERGE inventory = %v, want %v (a relationship type gained or lost a property-keyed MERGE occurrence somewhere in this package's non-test source)", got, want)
	}
}

// scanPropertyKeyedRelationshipMergeTypes parses every non-test .go file
// directly in this package directory and in the edge/writer leaf directory,
// counting each relationship type's property-keyed MERGE occurrences across
// every string literal in the file, regardless of the expression context it
// appears in.
func scanPropertyKeyedRelationshipMergeTypes(t *testing.T) map[string]int {
	t.Helper()

	fset := token.NewFileSet()
	counts := map[string]int{}
	// The provenance family (DERIVED_FROM, PUBLISHES x2, BUILT_FROM) moved to
	// the edge/writer leaf (#6694); its templates stay in this inventory so a
	// property folded into one of those types still fails the allow-list.
	// The canonical edge-domain families (DECLARES_CODEOWNER, PINS_SUBMODULE,
	// one RUNS_ON) moved to the canonical/node leaf (#6694); their templates
	// stay in this inventory for the same reason.
	// generic/ is included so any hardcoded property-keyed MERGE literal added
	// there is also caught; dynamic generic edge specs (such as the production
	// codeowners_ownership DECLARES_CODEOWNER {pattern, source_path} writer)
	// are pinned via edge/materialized/single_type_families.go and
	// rulepack.TestBundledRulePackPropertyKeyedEdgeInventory.
	for _, dir := range []string{
		".",
		"canonical/node",
		"canonical/writer",
		"crossplane",
		"edge/writer",
		"edge/writer/advisory",
		"edge/writer/code/call",
		"edge/writer/code/evidence",
		"edge/writer/deployable",
		"edge/writer/incident",
		"edge/writer/kubernetes/correlation",
		"edge/writer/observability",
		"edge/writer/provenance",
		"generic",
		"reconciliation",
		"retirement",
		"retry",
		"tfstate",
	} {
		scanPropertyKeyedRelationshipMergeDir(t, fset, counts, dir)
	}
	return counts
}

func scanPropertyKeyedRelationshipMergeDir(t *testing.T, fset *token.FileSet, counts map[string]int, dir string) {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read package directory: %v", err)
	}

	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}

		path := filepath.Join(dir, name)
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}

		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			text, err := strconv.Unquote(lit.Value)
			if err != nil {
				return true
			}
			for relType, n := range countPropertyKeyedMergeTypes(text) {
				counts[relType] += n
			}
			return true
		})
	}
}

// clauseKeywordPattern finds the Cypher clause keywords that decide which
// clause a relationship pattern sits in. Cypher keywords are case-insensitive,
// so a lowercase `merge` is a MERGE clause and a lowercase `match` is not; the
// scan upper-cases the captured keyword before comparing it.
var clauseKeywordPattern = regexp.MustCompile(`(?i)\b(OPTIONAL\s+MATCH|MATCH|MERGE|CREATE|WHERE|WITH|UNWIND|SET|DELETE|DETACH\s+DELETE|REMOVE|RETURN|CALL|FOREACH)\b`)

// countPropertyKeyedMergeTypes counts, per relationship type, the
// property-keyed relationship patterns in one Cypher string that sit in a
// MERGE clause. A pattern in a MATCH clause (`MATCH ...-[e:TYPE {k: v}]->...`)
// reads an existing edge and creates no identity, so it is not counted: the
// inventory guards property-keyed MERGE identities, and an edge-update
// statement that re-matches the same edge by its identity property must not
// inflate the type's count (#11161).
func countPropertyKeyedMergeTypes(text string) map[string]int {
	counts := map[string]int{}
	keywords := clauseKeywordPattern.FindAllStringSubmatchIndex(text, -1)
	for _, m := range propertyKeyedMergeTypePattern.FindAllStringSubmatchIndex(text, -1) {
		clause := ""
		for _, k := range keywords {
			if k[0] >= m[0] {
				break
			}
			clause = strings.ToUpper(text[k[2]:k[3]])
		}
		if clause == "MERGE" {
			counts[text[m[2]:m[3]]]++
		}
	}
	return counts
}

// TestCountPropertyKeyedMergeTypesOnlyCountsMergeClauses pins the MERGE-clause
// filter: the inventory counts a property-keyed relationship MERGE, not a
// MATCH that re-reads the same edge by its identity property.
func TestCountPropertyKeyedMergeTypesOnlyCountsMergeClauses(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		text string
		want map[string]int
	}{
		{
			name: "merge counts",
			text: "UNWIND $rows AS row\nMERGE (r)-[e:AFFECTED_BY {package_id: row.package_id}]->(g)",
			want: map[string]int{"AFFECTED_BY": 1},
		},
		{
			name: "match with identity map is not counted",
			text: "UNWIND $rows AS row\nMATCH (r)-[e:AFFECTED_BY {package_id: row.package_id}]->(g)\nSET e.purl = row.purl",
			want: map[string]int{},
		},
		{
			name: "optional match is not counted",
			text: "OPTIONAL MATCH (r)-[e:AFFECTED_BY {package_id: row.package_id}]->(g)",
			want: map[string]int{},
		},
		{
			name: "match then merge counts only the merge",
			text: "MATCH (a)-[x:DEPENDS_ON {k: 1}]->(b)\nMERGE (a)-[e:RUNS_ON {k: 2}]->(c)",
			want: map[string]int{"RUNS_ON": 1},
		},
		{
			name: "lowercase merge counts",
			text: "unwind $rows as row\nmerge (r)-[e:AFFECTED_BY {package_id: $p}]->(g)",
			want: map[string]int{"AFFECTED_BY": 1},
		},
		{
			name: "lowercase match is not counted",
			text: "unwind $rows as row\nmatch (r)-[e:AFFECTED_BY {package_id: $p}]->(g)",
			want: map[string]int{},
		},
		{
			name: "lowercase optional match with extra whitespace is not counted",
			text: "optional   match (r)-[e:AFFECTED_BY {package_id: $p}]->(g)",
			want: map[string]int{},
		},
		{
			name: "mixed-case merge after a match counts only the merge",
			text: "Match (a)-[x:DEPENDS_ON {k: 1}]->(b)\nMerge (a)-[e:RUNS_ON {k: 2}]->(c)",
			want: map[string]int{"RUNS_ON": 1},
		},
		{
			name: "fmt verb type in merge counts",
			text: "MERGE (a)-[e:%s {k: 1}]->(b)",
			want: map[string]int{"%s": 1},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := countPropertyKeyedMergeTypes(tc.text); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("countPropertyKeyedMergeTypes() = %v, want %v", got, tc.want)
			}
		})
	}
}
