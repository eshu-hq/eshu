// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"strings"
	"testing"
)

// TestRepositoryDependencyRelationshipTypesPinsEightTypes locks the #10826
// single source: exactly these eight types in this order, so the read-model
// count and every graph fallback agree, including CORRELATES_DEPLOYABLE_UNIT.
func TestRepositoryDependencyRelationshipTypesPinsEightTypes(t *testing.T) {
	t.Parallel()
	want := []string{
		"DEPENDS_ON",
		"USES_MODULE",
		"DEPLOYS_FROM",
		"DISCOVERS_CONFIG_IN",
		"PROVISIONS_DEPENDENCY_FOR",
		"READS_CONFIG_FROM",
		"RUNS_ON",
		"CORRELATES_DEPLOYABLE_UNIT",
	}
	got := RepositoryDependencyRelationshipTypes()
	if len(got) != len(want) {
		t.Fatalf("types = %q; want %d types %q", got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("types = %q; want %q", got, want)
		}
	}
}

// TestRepositoryDependencyRelationshipTypesReturnsACopy proves the accessor
// does not expose the shared slice: mutating the result must not change the
// next call.
func TestRepositoryDependencyRelationshipTypesReturnsACopy(t *testing.T) {
	t.Parallel()
	first := RepositoryDependencyRelationshipTypes()
	first[0] = "MUTATED"
	if second := RepositoryDependencyRelationshipTypes(); second[0] != "DEPENDS_ON" {
		t.Fatalf("second call = %q; want the shared set unchanged", second)
	}
}

// TestRepositoryDependencyRelationshipCypherAlternationIsByteIdentical pins the
// fragment byte-for-byte against the alternation the graph fallback queries
// already splice inline.
func TestRepositoryDependencyRelationshipCypherAlternationIsByteIdentical(t *testing.T) {
	t.Parallel()
	const want = "DEPENDS_ON|USES_MODULE|DEPLOYS_FROM|DISCOVERS_CONFIG_IN|PROVISIONS_DEPENDENCY_FOR|READS_CONFIG_FROM|RUNS_ON|CORRELATES_DEPLOYABLE_UNIT"
	if got := RepositoryDependencyRelationshipCypherAlternation(); got != want {
		t.Fatalf("cypher alternation = %q; want %q", got, want)
	}
}

// TestRepositoryDependencyRelationshipSQLListIsByteIdentical pins the fragment
// byte-for-byte against the IN lists the resolved_relationships readers
// already carry inline.
func TestRepositoryDependencyRelationshipSQLListIsByteIdentical(t *testing.T) {
	t.Parallel()
	const want = "\t\t'DEPENDS_ON',\n" +
		"\t\t'USES_MODULE',\n" +
		"\t\t'DEPLOYS_FROM',\n" +
		"\t\t'DISCOVERS_CONFIG_IN',\n" +
		"\t\t'PROVISIONS_DEPENDENCY_FOR',\n" +
		"\t\t'READS_CONFIG_FROM',\n" +
		"\t\t'RUNS_ON',\n" +
		"\t\t'CORRELATES_DEPLOYABLE_UNIT'"
	if got := RepositoryDependencyRelationshipSQLList(); got != want {
		t.Fatalf("SQL list = %q; want %q", got, want)
	}
}

// TestRepositoryDependencyRelationshipFragmentsAgreeWithTypes proves both
// fragments derive from the same eight types: every type appears quoted in
// the SQL list and bare in the Cypher alternation, with no extras.
func TestRepositoryDependencyRelationshipFragmentsAgreeWithTypes(t *testing.T) {
	t.Parallel()
	types := RepositoryDependencyRelationshipTypes()
	sqlList := RepositoryDependencyRelationshipSQLList()
	alternation := RepositoryDependencyRelationshipCypherAlternation()
	for _, relType := range types {
		if !strings.Contains(sqlList, "'"+relType+"'") {
			t.Fatalf("SQL list missing %q: %q", relType, sqlList)
		}
		if !strings.Contains("|"+alternation+"|", "|"+relType+"|") {
			t.Fatalf("cypher alternation missing %q: %q", relType, alternation)
		}
	}
	if got := len(strings.Split(alternation, "|")); got != len(types) {
		t.Fatalf("cypher alternation holds %d types; want %d", got, len(types))
	}
	if got := strings.Count(sqlList, "'"); got != 2*len(types) {
		t.Fatalf("SQL list holds %d quoted values; want %d", got/2, len(types))
	}
}
