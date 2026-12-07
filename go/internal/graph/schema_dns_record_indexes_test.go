// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"slices"
	"testing"
)

func TestDNSRecordSchemaConstraintAndIndexLandOnBothBackends(t *testing.T) {
	t.Parallel()

	const wantConstraint = "CREATE CONSTRAINT d_n_s_record_uid_unique IF NOT EXISTS FOR (n:DNSRecord) REQUIRE n.uid IS UNIQUE"
	const wantIndex = "CREATE INDEX dns_record_scope_id IF NOT EXISTS FOR (d:DNSRecord) ON (d.scope_id)"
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
