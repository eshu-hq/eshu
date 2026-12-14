// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import "fmt"

// fulltextIndex pairs the procedure-based fulltext statement NornicDB executes
// with the modern CREATE FULLTEXT INDEX form Neo4j executes (#7675).
type fulltextIndex struct {
	primary  string
	fallback string
}

// SchemaStatements returns the complete ordered list of Cypher statements
// that EnsureSchema would execute. Useful for inspection and testing.
func SchemaStatements() []string {
	// Keep the legacy no-argument helper on Neo4j. Runtime bootstraps that
	// need the configured default call SchemaStatementsForBackend instead.
	stmts, _ := SchemaStatementsForBackend(SchemaBackendNeo4j)
	return stmts
}

// SchemaStatementsForBackend returns the ordered Cypher schema statements for
// a specific graph backend without executing them.
func SchemaStatementsForBackend(backend SchemaBackend) ([]string, error) {
	dialect, err := schemaDialectForBackend(backend)
	if err != nil {
		return nil, err
	}

	stmts := make([]string, 0,
		len(schemaConstraints)+
			2*len(uidConstraintLabels)+
			len(schemaPerformanceIndexes)+
			len(neo4jRetirementLookupIndexes)+
			len(schemaFulltextIndexes))
	stmts = append(stmts, retiredConstraintDrops(dialect.retiredConstraints)...)
	for _, cypher := range schemaConstraints {
		if cypher = dialect.constraint(cypher); cypher != "" {
			stmts = append(stmts, cypher)
		}
	}
	stmts = append(stmts, schemaPerformanceIndexes...)
	if dialect.includeNeo4jUIDLookupIndexes {
		stmts = append(stmts, neo4jUIDLookupIndexes...)
	}
	if dialect.includeRetirementLookupIndexes {
		stmts = append(stmts, neo4jRetirementLookupIndexes...)
	}
	if dialect.includeInfraSearchKeyIndex {
		stmts = append(stmts, neo4jInfraSearchKeyIndexes...)
	}
	if dialect.includeDocumentationWorkItemKeyIndex {
		stmts = append(stmts, neo4jDocumentationWorkItemKeyIndexes...)
	}
	stmts = append(stmts, dialect.retiredConstraintPathIndexes...)
	if dialect.includeMergeLookupIndexes {
		stmts = append(stmts, nornicDBMergeLookupIndexes...)
	}
	// The retired lookup-index drops run immediately before the uid
	// constraints they unblock (#11535): on 1.5.x the constraint throws
	// IndexAlreadyExists while the plain index on the same (label, uid)
	// still exists.
	if dialect.dropUIDLookupIndexes {
		stmts = append(stmts, nornicDBUIDLookupIndexDrops()...)
	}
	stmts = append(stmts, dialect.retiredUIDIndexDrops...)
	for _, label := range uidConstraintLabels {
		stmts = append(stmts, fmt.Sprintf(
			"CREATE CONSTRAINT %s_uid_unique IF NOT EXISTS FOR (n:%s) REQUIRE n.uid IS UNIQUE",
			labelToSnake(label), label,
		))
	}
	for _, ft := range schemaFulltextIndexes {
		stmts = append(stmts, dialect.fulltextForms(ft)...)
	}
	return stmts, nil
}
