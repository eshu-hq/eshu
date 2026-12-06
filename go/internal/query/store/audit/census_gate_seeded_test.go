// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// censusFixture writes one fixture package holding the given Go source after
// its package clause and returns the census row for it under known. A package
// the census omits (no stores, no unresolved) comes back as the zero Used.
func censusFixture(t *testing.T, source string, known map[string]struct{}) audit.Used {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "fixture")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "store.go"), []byte("package fixture\n\n"+source), 0o600); err != nil {
		t.Fatal(err)
	}
	found, err := audit.Census(root, known)
	if err != nil {
		t.Fatal(err)
	}
	return found["fixture"]
}

func fixtureKnown() map[string]struct{} {
	return map[string]struct{}{"code_function_fingerprint": {}, "fact_records": {}}
}

func storeTokens(used audit.Used) []string {
	out := make([]string, 0, len(used.Stores))
	for token := range used.Stores {
		out = append(out, token)
	}
	sort.Strings(out)
	return out
}

// TestCensusGateBareAliasAttributes is the seeded pair for the bare-alias
// recall hole (#11960): a fragment that names a known relation with a bare
// alias attributes to its read_table token, as does the same fragment cut
// off right after the alias, and the real semanticsearch package appears in
// the tree census with exactly its two declared tokens.
func TestCensusGateBareAliasAttributes(t *testing.T) {
	const fingerprint = audit.ReadTablePrefix + "code_function_fingerprint"
	for name, source := range map[string]string{
		"bare alias with clause": "const q = `SELECT f.id FROM code_function_fingerprint f WHERE f.repo_id = $1`",
		"bare alias at end":      "const q = `SELECT f.id FROM code_function_fingerprint f`",
	} {
		t.Run(name, func(t *testing.T) {
			used := censusFixture(t, source, fixtureKnown())
			if got := storeTokens(used); len(got) != 1 || got[0] != fingerprint {
				t.Errorf("stores = %v, want [%s]", got, fingerprint)
			}
			if len(used.Unresolved) != 0 {
				t.Errorf("unresolved = %v, want none", used.Unresolved)
			}
		})
	}

	used, ok := census(t)["semanticsearch"]
	if !ok {
		t.Fatal("the tree census has no semanticsearch row: its bare-alias reads are invisible")
	}
	want := []string{audit.StoreContentSearch, audit.ReadTablePrefix + "search_vector_build_materialization"}
	if got := storeTokens(used); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("semanticsearch stores = %v, want %v", got, want)
	}
	if len(used.Unresolved) != 0 {
		t.Errorf("semanticsearch unresolved = %v, want none", used.Unresolved)
	}

	rootUsed, ok := census(t)["."]
	if !ok {
		t.Fatal("the tree census has no root package row")
	}
	if _, ok := rootUsed.Stores[fingerprint]; !ok {
		t.Errorf("root stores = %v, want %s among them", storeTokens(rootUsed), fingerprint)
	}
}

// TestCensusGateProseStaysOut pins the admission stage: a gate-shaped literal
// whose FROM or JOIN names no known relation is prose, so it yields no store
// and no unresolved entry and never reaches the classifier.
func TestCensusGateProseStaysOut(t *testing.T) {
	for name, literal := range map[string]string{
		"copied from":   "value copied from the store today",
		"such as":       "collected from systems such as Confluence",
		"end of string": "from owner ledger",
		"openapi json":  `{"description":"collected from systems such as Confluence","enum":["fact_kind"],"example":"coalesce(fact_kind, other)"}`,
	} {
		t.Run(name, func(t *testing.T) {
			used := censusFixture(t, "const q = `"+literal+"`", fixtureKnown())
			if len(used.Stores) != 0 || len(used.Unresolved) != 0 {
				t.Errorf("prose produced stores=%v unresolved=%v, want neither", storeTokens(used), used.Unresolved)
			}
		})
	}
}

// TestCensusGateFormatVerbsAndCommaAttribute covers the format-string shapes
// the widened gate admits: a verb right after the relation, a verb on the
// next line, and a comma-separated FROM list. Each lands on the fact_records
// token its kind names, with nothing unresolved.
func TestCensusGateFormatVerbsAndCommaAttribute(t *testing.T) {
	const kind = "const k = \"reducer_supply_chain_impact_finding\"\n"
	for name, source := range map[string]string{
		"adjacent verb": "const q = `SELECT payload FROM fact_records%s WHERE fact_kind = $1`",
		"newline verb":  "const q = `SELECT payload FROM fact_records\n%s\nWHERE fact_kind = $1`",
		"comma list":    "const q = `SELECT payload FROM fact_records, code_function_fingerprint f WHERE fact_kind = $1`",
	} {
		t.Run(name, func(t *testing.T) {
			used := censusFixture(t, kind+source, fixtureKnown())
			if _, ok := used.Stores[audit.StoreFactRecordsReducer]; !ok {
				t.Errorf("stores = %v, want %s among them", storeTokens(used), audit.StoreFactRecordsReducer)
			}
			if name == "comma list" {
				if _, ok := used.Stores[audit.ReadTablePrefix+"code_function_fingerprint"]; !ok {
					t.Errorf("stores = %v, want the fingerprint read_table token among them", storeTokens(used))
				}
			}
			if len(used.Unresolved) != 0 {
				t.Errorf("unresolved = %v, want none", used.Unresolved)
			}
		})
	}
}

// TestCensusGateSkippedKnownRelationFailsClosed is the net: a fragment the
// gate still cannot shape but that names a known relation in FROM position
// lands in Unresolved instead of being skipped unseen.
func TestCensusGateSkippedKnownRelationFailsClosed(t *testing.T) {
	used := censusFixture(t,
		"const q = `SELECT payload FROM fact_records TABLESAMPLE BERNOULLI (10) WHERE fact_kind = $1`",
		fixtureKnown())
	if len(used.Unresolved) != 1 || !strings.Contains(used.Unresolved[0], "fact_records") {
		t.Fatalf("unresolved = %v, want one entry naming fact_records", used.Unresolved)
	}
	if len(used.Stores) != 0 {
		t.Errorf("stores = %v, want none: the skipped shape attributes nothing", storeTokens(used))
	}
}

// TestCensusGateCTEFragmentStaysSilent pins net scope: a gate-failing
// fragment that reads a CTE the package itself defines is not a skipped
// store read, because the classifier attributes no token to a CTE-bound
// reference. The net must stay silent for it.
func TestCensusGateCTEFragmentStaysSilent(t *testing.T) {
	source := "const a = `WITH branch_b AS (SELECT id FROM code_function_fingerprint f WHERE f.repo_id = $1)`\n" +
		"const b = `SELECT id FROM branch_b\n)`"
	used := censusFixture(t, source, fixtureKnown())
	if len(used.Unresolved) != 0 {
		t.Errorf("unresolved = %v, want none (branch_b is a package CTE)", used.Unresolved)
	}
}

// TestCensusGateCommaChasedProseStaysOut pins admission scope: an unrecognized
// leading noun stops FROM-list comma walking before the comma, so a known table
// name reached only by walking commas across prose is not a FROM-list item and
// yields no store and no unresolved entry.
func TestCensusGateCommaChasedProseStaysOut(t *testing.T) {
	known := fixtureKnown()
	known["repository_retirements"] = struct{}{}
	known["as"] = struct{}{}
	for name, literal := range map[string]string{
		"chased table": `{"description":"rows copied from the store, repository_retirements, and queue sections are withheld"}`,
		"chased as":    `{"description":"derived from the payload, as documented for callers"}`,
	} {
		t.Run(name, func(t *testing.T) {
			used := censusFixture(t, "const q = `"+literal+"`", known)
			if len(used.Stores) != 0 || len(used.Unresolved) != 0 {
				t.Errorf("prose produced stores=%v unresolved=%v, want neither", storeTokens(used), used.Unresolved)
			}
		})
	}
}

// TestCensusGateNonFirstCommaItemAttributesOrFailsClosed is the seeded
// RED/GREEN pair for the non-first FROM-list-item residual (#11960): when a
// FROM list starts with a recognized non-store SQL source (a structural table,
// CTE, call-shaped name (`name(`), system catalog, or parenthesized subquery),
// admission walks past its comma to a store-bearing relation in a later
// position, attributing gate-passing shapes and failing closed on gate-failing
// shapes instead of skipping them silently.
func TestCensusGateNonFirstCommaItemAttributesOrFailsClosed(t *testing.T) {
	const fingerprint = audit.ReadTablePrefix + "code_function_fingerprint"
	for name, tc := range map[string]struct {
		source string
		want   string
	}{
		"structural then fact_records": {
			source: "const q = `SELECT f.payload FROM ingestion_scopes s, fact_records f WHERE f.fact_kind = 'reducer_x'`",
			want:   audit.StoreFactRecordsReducer,
		},
		"cte then fingerprint": {
			source: "const q = `WITH active AS (SELECT 1) SELECT f.id FROM active a, code_function_fingerprint f WHERE f.repo_id = $1`",
			want:   fingerprint,
		},
		"function then fingerprint": {
			source: "const q = `SELECT f.id FROM unnest($1::text[]) u, code_function_fingerprint f WHERE f.repo_id = $1`",
			want:   fingerprint,
		},
		"system catalog then fingerprint": {
			source: "const q = `SELECT f.id FROM pg_class c, code_function_fingerprint f WHERE f.repo_id = $1`",
			want:   fingerprint,
		},
		"structural then function then fingerprint": {
			source: "const q = `SELECT f.id FROM ingestion_scopes s, unnest($1::text[]) u, code_function_fingerprint f WHERE f.repo_id = $1`",
			want:   fingerprint,
		},
	} {
		t.Run(name, func(t *testing.T) {
			used := censusFixture(t, tc.source, fixtureKnown())
			if got := storeTokens(used); len(got) != 1 || got[0] != tc.want {
				t.Errorf("stores = %v, want [%s]", got, tc.want)
			}
			if len(used.Unresolved) != 0 {
				t.Errorf("unresolved = %v, want none", used.Unresolved)
			}
		})
	}

	t.Run("subquery then gate-failing fact_records fails closed", func(t *testing.T) {
		used := censusFixture(t,
			"const q = `SELECT f.payload FROM (SELECT 1) sub, fact_records TABLESAMPLE BERNOULLI (10) WHERE f.fact_kind = 'reducer_x'`",
			fixtureKnown())
		if len(used.Unresolved) != 1 || !strings.Contains(used.Unresolved[0], "fact_records") {
			t.Fatalf("unresolved = %v, want one entry naming fact_records", used.Unresolved)
		}
		if len(used.Stores) != 0 {
			t.Errorf("stores = %v, want none: the skipped shape attributes nothing", storeTokens(used))
		}
	})

	t.Run("parenthesized mixed SQL source and unrecognized ref stops comma walk", func(t *testing.T) {
		used := censusFixture(t,
			"const q = `SELECT f.id FROM (ingestion_scopes s, the) grp, code_function_fingerprint f WHERE f.repo_id = $1`",
			fixtureKnown())
		if len(used.Stores) != 0 || len(used.Unresolved) != 0 {
			t.Errorf("mixed parenthesized item produced stores=%v unresolved=%v, want neither", storeTokens(used), used.Unresolved)
		}
	})
}

// TestKnownRelationsIgnoresCommentAndTemplateProse pins the schema scan:
// CREATE TABLE words inside comments and a templated (%s) table name mint
// no relation; only a real CREATE statement does.
func TestKnownRelationsIgnoresCommentAndTemplateProse(t *testing.T) {
	root := t.TempDir()
	source := "package schema\n\n" +
		"// The single CREATE TABLE AS that expanded every pair at once.\n" +
		"// CREATE TABLE takes no lock on an existing table.\n" +
		"const a = `CREATE TABLE IF NOT EXISTS real_table (id TEXT)`\n" +
		"const b = `CREATE TABLE IF NOT EXISTS %s (id TEXT)`\n"
	if err := os.WriteFile(filepath.Join(root, "schema.go"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	known, err := audit.KnownRelations(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(known) != 1 {
		t.Fatalf("known = %v, want only real_table", known)
	}
	if _, ok := known["real_table"]; !ok {
		t.Fatalf("known = %v, want real_table", known)
	}
}

// TestCensusGateKindInFunctionStillFailsClosed keeps the preserved channel:
// fact_kind as a function argument on a genuine fact_records fragment is
// admitted (fact_records is known) and still fails closed in the classifier.
func TestCensusGateKindInFunctionStillFailsClosed(t *testing.T) {
	used := censusFixture(t,
		"const q = `SELECT payload FROM fact_records WHERE lower(fact_kind) = $1`",
		fixtureKnown())
	found := false
	for _, reason := range used.Unresolved {
		if strings.Contains(reason, "fact_kind is an argument of a function call") {
			found = true
		}
	}
	if !found {
		t.Fatalf("unresolved = %v, want the fact_kind function-argument failure", used.Unresolved)
	}
}
