// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"slices"
	"testing"
)

// TestSchemaRegistersWorkItemAndDocumentationUIDConstraints pins the #12263
// uid uniqueness constraints on both backends: the WorkItem, DocumentationDocument,
// and DocumentationSection writers MERGE on uid alone.
func TestSchemaRegistersWorkItemAndDocumentationUIDConstraints(t *testing.T) {
	t.Parallel()

	want := []string{
		"CREATE CONSTRAINT work_item_uid_unique IF NOT EXISTS FOR (n:WorkItem) REQUIRE n.uid IS UNIQUE",
		"CREATE CONSTRAINT documentation_document_uid_unique IF NOT EXISTS FOR (n:DocumentationDocument) REQUIRE n.uid IS UNIQUE",
		"CREATE CONSTRAINT documentation_section_uid_unique IF NOT EXISTS FOR (n:DocumentationSection) REQUIRE n.uid IS UNIQUE",
	}
	for _, backend := range []SchemaBackend{SchemaBackendNeo4j, SchemaBackendNornicDB} {
		stmts, err := SchemaStatementsForBackend(backend)
		if err != nil {
			t.Fatalf("SchemaStatementsForBackend(%s) error = %v", backend, err)
		}
		for _, stmt := range want {
			if !slices.Contains(stmts, stmt) {
				t.Errorf("%s schema missing %q", backend, stmt)
			}
		}
	}
}

// TestNeo4jDropsRetiredDocumentationSectionUIDIndexBeforeConstraint pins the
// upgrade path: a Neo4j store bootstrapped before #12263 carries the #7057
// documentation_section_uid RANGE index, and Neo4j refuses a uniqueness
// constraint on the same (label, property) while that index exists. The drop
// must run before the constraint, on Neo4j only, and the index must no longer
// be created.
func TestNeo4jDropsRetiredDocumentationSectionUIDIndexBeforeConstraint(t *testing.T) {
	t.Parallel()

	const (
		drop       = "DROP INDEX documentation_section_uid IF EXISTS"
		create     = "CREATE INDEX documentation_section_uid IF NOT EXISTS FOR (s:DocumentationSection) ON (s.uid)"
		constraint = "CREATE CONSTRAINT documentation_section_uid_unique IF NOT EXISTS FOR (n:DocumentationSection) REQUIRE n.uid IS UNIQUE"
	)
	neo4j, err := SchemaStatementsForBackend(SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("SchemaStatementsForBackend(neo4j) error = %v", err)
	}
	dropAt, constraintAt := slices.Index(neo4j, drop), slices.Index(neo4j, constraint)
	if dropAt < 0 || constraintAt < 0 || dropAt > constraintAt {
		t.Fatalf("neo4j drop at %d, constraint at %d; want drop before constraint", dropAt, constraintAt)
	}
	if slices.Contains(neo4j, create) {
		t.Fatalf("neo4j schema still creates the retired index %q", create)
	}
	nornic, err := SchemaStatementsForBackend(SchemaBackendNornicDB)
	if err != nil {
		t.Fatalf("SchemaStatementsForBackend(nornicdb) error = %v", err)
	}
	if slices.Contains(nornic, drop) {
		t.Fatalf("nornicdb schema must not carry %q", drop)
	}
	dialect, err := schemaDialectForBackend(SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("schemaDialectForBackend(neo4j) error = %v", err)
	}
	if got, want := schemaStatementTotal(dialect), len(neo4j); got != want {
		t.Fatalf("schemaStatementTotal(neo4j) = %d, want %d", got, want)
	}
}
