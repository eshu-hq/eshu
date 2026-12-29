// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package graph schema.go provides Neo4j schema initialization.
//
// EnsureSchema creates all node constraints, performance indexes, and
// full-text indexes required by Eshu. The constraint
// and index definitions are the checked-in Go-owned schema contract for the
// rewritten platform. The flat DDL tables those routines iterate over live in
// schema_tables.go in this package.
package graph

import (
	"context"
	"fmt"
	"log/slog"

	sdkgraph "github.com/eshu-hq/eshu-sdk/runtimecontract/graph"
)

// SchemaBackend identifies the graph database dialect used for schema DDL.
type SchemaBackend string

const (
	// SchemaBackendNeo4j preserves Eshu's shared production schema contract.
	SchemaBackendNeo4j SchemaBackend = "neo4j"
)

// neo4jRetiredUIDIndexDrops guards the #12263 upgrade on Neo4j: a store
// bootstrapped before #12263 carries the #7057 documentation_section_uid RANGE
// index, and Neo4j refuses a uniqueness constraint on the same (label,
// property) while an index on it exists. The drop runs immediately before the
// uid constraints (IF EXISTS keeps it idempotent on a fresh store); the
// documentation_section_uid_unique constraint's own backing index is the only
// DocumentationSection uid index afterwards.
var neo4jRetiredUIDIndexDrops = []string{
	"DROP INDEX documentation_section_uid IF EXISTS",
}

// EnsureSchema creates all constraints and indexes required by the platform
// context graph. Each statement is executed individually; failures are logged
// as warnings but do not abort the remaining statements.
func EnsureSchema(ctx context.Context, executor sdkgraph.CypherExecutor, logger *slog.Logger) error {
	return EnsureSchemaWithBackend(ctx, executor, logger, SchemaBackendNeo4j)
}

// EnsureSchemaWithBackend creates all constraints and indexes required by the
// selected graph backend.
func EnsureSchemaWithBackend(ctx context.Context, executor sdkgraph.CypherExecutor, logger *slog.Logger, backend SchemaBackend) error {
	return ensureSchemaWithBackend(ctx, executor, logger, backend, false)
}

// EnsureSchemaWithBackendStrict creates the selected graph backend schema and
// returns an error when any non-context DDL statement fails.
func EnsureSchemaWithBackendStrict(ctx context.Context, executor sdkgraph.CypherExecutor, logger *slog.Logger, backend SchemaBackend) error {
	return ensureSchemaWithBackend(ctx, executor, logger, backend, true)
}

type schemaDialect struct {
	backend    SchemaBackend
	constraint func(string) string
	// includeNeo4jUIDLookupIndexes adds neo4jUIDLookupIndexes (#7057).
	includeNeo4jUIDLookupIndexes bool
	// includeInfraSearchKeyIndex adds the #7245 infra search key FULLTEXT
	// index (neo4jInfraSearchKeyIndexes).
	includeInfraSearchKeyIndex bool
	// includeDocumentationWorkItemKeyIndex adds the #12263 keyword FULLTEXT
	// index over DocumentationDocument.referenced_work_item_keys
	// (neo4jDocumentationWorkItemKeyIndexes).
	includeDocumentationWorkItemKeyIndex bool
	// includeRetirementLookupIndexes adds the #8659 retirement RANGE
	// indexes (neo4jRetirementLookupIndexes).
	includeRetirementLookupIndexes bool
	// retiredConstraints names the uniqueness constraints narrower than the
	// canonical uid identity that this dialect drops (DROP CONSTRAINT ... IF
	// EXISTS) before any other statement (#7095).
	retiredConstraints []string
	// retiredUIDIndexDrops are DROP INDEX guards for plain uid indexes a uid
	// uniqueness constraint now replaces (#12263). They run immediately
	// before the uid constraints.
	retiredUIDIndexDrops []string
	// retiredConstraintPathIndexes are the non-unique path indexes that keep the
	// reads the retired constraints served. Empty when no read needs one.
	retiredConstraintPathIndexes []string
}

func schemaDialectForBackend(backend SchemaBackend) (schemaDialect, error) {
	normalized, err := normalizeSchemaBackend(backend)
	if err != nil {
		return schemaDialect{}, err
	}
	return schemaDialect{
		backend:                              normalized,
		constraint:                           neo4jSchemaConstraint,
		includeNeo4jUIDLookupIndexes:         true,
		includeInfraSearchKeyIndex:           true,
		includeDocumentationWorkItemKeyIndex: true,
		includeRetirementLookupIndexes:       true,
		retiredConstraints:                   neo4jRetiredUniqueConstraints,
		retiredConstraintPathIndexes:         neo4jRetiredConstraintPathIndexes,
		retiredUIDIndexDrops:                 neo4jRetiredUIDIndexDrops,
	}, nil
}

func normalizeSchemaBackend(backend SchemaBackend) (SchemaBackend, error) {
	switch backend {
	case "", SchemaBackendNeo4j:
		return SchemaBackendNeo4j, nil
	default:
		return "", fmt.Errorf("unsupported schema backend %q", backend)
	}
}

func neo4jSchemaConstraint(cypher string) string {
	if isNeo4jRetiredConstraint(cypher) {
		return ""
	}
	return cypher
}

// executeSchemaStatement runs one DDL statement through the executor.
func executeSchemaStatement(ctx context.Context, executor sdkgraph.CypherExecutor, cypher string) error {
	return executor.ExecuteCypher(ctx, sdkgraph.CypherStatement{
		Cypher:     cypher,
		Parameters: map[string]any{},
	})
}
