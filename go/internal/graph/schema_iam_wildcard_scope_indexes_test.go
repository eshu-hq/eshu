// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"slices"
	"testing"
)

func TestIAMWildcardScopeSchemaConstraintAndIndexLandOnBothBackends(t *testing.T) {
	t.Parallel()

	const wantConstraint = "CREATE CONSTRAINT i_a_m_wildcard_scope_uid_unique IF NOT EXISTS FOR (n:IAMWildcardScope) REQUIRE n.uid IS UNIQUE"
	const wantIndex = "CREATE INDEX iam_wildcard_scope_scope_id IF NOT EXISTS FOR (n:IAMWildcardScope) ON (n.scope_id)"
	for _, backend := range []SchemaBackend{SchemaBackendNeo4j, SchemaBackendNornicDB} {
		statements, err := SchemaStatementsForBackend(backend)
		if err != nil {
			t.Fatalf("SchemaStatementsForBackend(%q) error = %v", backend, err)
		}
		if !slices.Contains(statements, wantConstraint) {
			t.Fatalf("%s schema missing %q", backend, wantConstraint)
		}
		if !slices.Contains(statements, wantIndex) {
			t.Fatalf("%s schema missing %q", backend, wantIndex)
		}
	}
}
