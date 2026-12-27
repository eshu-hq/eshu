// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"context"
	"slices"
	"strings"
	"testing"

	sdkgraph "github.com/eshu-hq/eshu-sdk/runtimecontract/graph"
)

// infraSearchKeyIndexStatement is the exact #7245 DDL the ruling fixed: one
// keyword FULLTEXT index over the key and the string overflow flag of the 27
// infra search labels, strongly consistent.
const infraSearchKeyIndexStatement = "CREATE FULLTEXT INDEX infra_search_key_ft IF NOT EXISTS " +
	"FOR (n:CloudResource|K8sResource|KustomizeOverlay|TerraformResource|TerraformStateResource|" +
	"TerraformModule|TerraformVariable|TerraformOutput|TerraformDataSource|TerraformProvider|" +
	"TerraformLocal|TerraformBackend|TerraformImport|TerraformMovedBlock|TerraformRemovedBlock|" +
	"TerraformCheck|TerraformLockProvider|TerraformBlock|TerragruntConfig|TerragruntDependency|" +
	"CloudFormationResource|ArgoCDApplication|ArgoCDApplicationSet|CrossplaneXRD|" +
	"CrossplaneComposition|HelmChart|HelmValues) " +
	"ON EACH [n.infra_search_key, n.infra_search_ovf] " +
	"OPTIONS {indexConfig: {`fulltext.analyzer`: 'keyword', `fulltext.eventually_consistent`: false}}"

// TestSchemaInfraSearchKeyIndexIsEmittedOnNeo4j pins the #7245 DDL: Neo4j lists
// and executes exactly the one FULLTEXT statement.
func TestSchemaInfraSearchKeyIndexIsEmittedOnNeo4j(t *testing.T) {
	t.Parallel()

	if got := len(InfraSearchKeyLabels()); got != 27 {
		t.Fatalf("InfraSearchKeyLabels() has %d labels, want 27", got)
	}
	listed, err := SchemaStatementsForBackend(SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("SchemaStatementsForBackend(neo4j) error = %v", err)
	}
	executor := &schemaRecordingExecutor{}
	if err := EnsureSchemaWithBackend(context.Background(), executor, nil, SchemaBackendNeo4j); err != nil {
		t.Fatalf("EnsureSchemaWithBackend(neo4j) error = %v", err)
	}
	executed := make([]string, 0, len(executor.calls))
	for _, call := range executor.calls {
		executed = append(executed, call.Cypher)
	}
	for name, stmts := range map[string][]string{"listed": listed, "executed": executed} {
		mentions := 0
		for _, stmt := range stmts {
			if strings.Contains(stmt, InfraSearchKeyProperty) || strings.Contains(stmt, InfraSearchOverflowProperty) {
				mentions++
				if stmt != infraSearchKeyIndexStatement {
					t.Errorf("%s statement = %q, want the ruled FULLTEXT DDL", name, stmt)
				}
			}
		}
		if mentions != 1 {
			t.Errorf("%s %d infra search key statements, want 1", name, mentions)
		}
	}
	if slices.ContainsFunc(schemaFulltextIndexes, func(stmt string) bool {
		return strings.Contains(stmt, InfraSearchKeyProperty)
	}) {
		t.Fatal("the infra search key index should remain in neo4jInfraSearchKeyIndexes, not schemaFulltextIndexes")
	}
}

// TestSchemaIndexKeysExcludeInfraSearchKeyIndex proves the RANGE key guard
// never measures the key or the flag: the FULLTEXT index tolerates the
// 32,000-byte keys the clause stores, and if the guard read it as a RANGE key
// it would drop every node whose key passes MaxIndexKeyBytes.
func TestSchemaIndexKeysExcludeInfraSearchKeyIndex(t *testing.T) {
	t.Parallel()

	keys, err := SchemaIndexKeys()
	if err != nil {
		t.Fatalf("SchemaIndexKeys() error = %v", err)
	}
	for _, key := range keys {
		if slices.Contains(key.Properties, InfraSearchKeyProperty) || slices.Contains(key.Properties, InfraSearchOverflowProperty) {
			t.Errorf("SchemaIndexKeys() includes %+v; the infra search key index must be excluded from the RANGE guard", key)
		}
	}
	if !isFulltextSchemaStatement(infraSearchKeyIndexStatement) {
		t.Fatal("isFulltextSchemaStatement(infra search key DDL) = false, want true")
	}
}

// TestGuardIndexKeyWritesKeepsOversizedInfraSearchKey is the behavioral half
// of the exclusion: a 40,000-byte value written to infra_search_key on an
// infra label is not a RANGE key, so the guard keeps the row. (The writer
// clause, not this guard, keeps the key under the term limit.)
func TestGuardIndexKeyWritesKeepsOversizedInfraSearchKey(t *testing.T) {
	t.Parallel()

	cypher := "UNWIND $rows AS row\nMERGE (n:CloudResource {uid: row.uid})\nSET n.infra_search_key = row.k"
	rows := []map[string]any{{"uid": "u1", "k": strings.Repeat("k", 40000)}}
	out, dropped, skip := GuardIndexKeyWrites(cypher, map[string]any{"rows": rows})
	if skip || len(dropped) != 0 {
		t.Fatalf("GuardIndexKeyWrites dropped %+v skip=%v; infra_search_key is not a RANGE key", dropped, skip)
	}
	if got := out["rows"].([]map[string]any); len(got) != 1 {
		t.Fatalf("kept rows = %d, want 1", len(got))
	}
}

// TestIsInfraSearchKeyLabel covers membership, a non-member, and copy
// semantics.
func TestIsInfraSearchKeyLabel(t *testing.T) {
	t.Parallel()

	if !IsInfraSearchKeyLabel("TerraformVariable") {
		t.Fatal("IsInfraSearchKeyLabel(TerraformVariable) = false, want true")
	}
	if IsInfraSearchKeyLabel("Function") {
		t.Fatal("IsInfraSearchKeyLabel(Function) = true, want false")
	}
	labels := InfraSearchKeyLabels()
	labels[0] = "Mutated"
	if InfraSearchKeyLabels()[0] == "Mutated" {
		t.Fatal("InfraSearchKeyLabels() returned the shared slice; want a copy")
	}
}

// TestInfraSearchKeyMatchesSDK pins the core schema_infra_search_key.go
// constants, label list (exact order and values), and label membership
// predicate to github.com/eshu-hq/eshu-sdk/runtimecontract/graph so core and
// SDK cannot drift while schema_infra_search_key.go stays byte-identical to
// the frozen graph schema (eshu-sdk#143 AC3).
func TestInfraSearchKeyMatchesSDK(t *testing.T) {
	t.Parallel()

	stringConsts := []struct {
		name string
		got  string
		want string
	}{
		{"InfraSearchKeyIndexName", InfraSearchKeyIndexName, sdkgraph.InfraSearchKeyIndexName},
		{"InfraSearchKeyProperty", InfraSearchKeyProperty, sdkgraph.InfraSearchKeyProperty},
		{"InfraSearchOverflowNo", InfraSearchOverflowNo, sdkgraph.InfraSearchOverflowNo},
		{"InfraSearchOverflowProperty", InfraSearchOverflowProperty, sdkgraph.InfraSearchOverflowProperty},
		{"InfraSearchOverflowYes", InfraSearchOverflowYes, sdkgraph.InfraSearchOverflowYes},
	}
	for _, tc := range stringConsts {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want SDK %q", tc.name, tc.got, tc.want)
		}
	}
	if InfraSearchKeyMaxChars != sdkgraph.InfraSearchKeyMaxChars {
		t.Errorf("InfraSearchKeyMaxChars = %d, want SDK %d", InfraSearchKeyMaxChars, sdkgraph.InfraSearchKeyMaxChars)
	}

	gotLabels := InfraSearchKeyLabels()
	wantLabels := sdkgraph.InfraSearchKeyLabels()
	if !slices.Equal(gotLabels, wantLabels) {
		t.Fatalf("InfraSearchKeyLabels() = %v, want SDK %v", gotLabels, wantLabels)
	}

	for _, label := range gotLabels {
		got := IsInfraSearchKeyLabel(label)
		want := sdkgraph.IsInfraSearchKeyLabel(label)
		if !got || got != want {
			t.Errorf("IsInfraSearchKeyLabel(%q) = %v, want true (SDK=%v)", label, got, want)
		}
	}

	for _, label := range []string{"", "Function", "Repository", "cloudresource", "CloudResource ", "UnknownLabel"} {
		got := IsInfraSearchKeyLabel(label)
		want := sdkgraph.IsInfraSearchKeyLabel(label)
		if got || got != want {
			t.Errorf("IsInfraSearchKeyLabel(%q) = %v, want false (SDK=%v)", label, got, want)
		}
	}
}
