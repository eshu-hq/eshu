// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"reflect"
	"slices"
	"testing"
)

// TestSchemaIndexesIncludeWorkloadInstanceEvidenceSource pins the
// workload_instance_evidence_source secondary index (#12221) so
// FindRetractCandidateInstanceIDs anchors on an index seek of provenance-owned
// WorkloadInstance nodes instead of scanning the full WorkloadInstance label.
func TestSchemaIndexesIncludeWorkloadInstanceEvidenceSource(t *testing.T) {
	t.Parallel()

	const want = "CREATE INDEX workload_instance_evidence_source IF NOT EXISTS FOR (i:WorkloadInstance) ON (i.evidence_source)"

	if !slices.Contains(SchemaStatements(), want) {
		t.Fatalf("SchemaStatements() missing %q", want)
	}
	for _, backend := range []SchemaBackend{SchemaBackendNeo4j, SchemaBackendNornicDB} {
		stmts, err := SchemaStatementsForBackend(backend)
		if err != nil {
			t.Fatalf("SchemaStatementsForBackend(%q) error = %v, want nil", backend, err)
		}
		if !slices.Contains(stmts, want) {
			t.Fatalf("SchemaStatementsForBackend(%q) missing %q", backend, want)
		}
	}

	byLabel := SchemaIndexKeysByLabel()
	found := false
	for _, props := range byLabel["WorkloadInstance"] {
		if reflect.DeepEqual(props, []string{"evidence_source"}) {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("SchemaIndexKeysByLabel()[%q] = %v, want [evidence_source] entry", "WorkloadInstance", byLabel["WorkloadInstance"])
	}
}
