// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"slices"
	"testing"
)

func TestToxicCombinationSchemaConstraintAndIndexesLandOnBothBackends(t *testing.T) {
	t.Parallel()

	want := []string{
		"CREATE CONSTRAINT toxic_combination_finding_uid_unique IF NOT EXISTS FOR (n:ToxicCombinationFinding) REQUIRE n.uid IS UNIQUE",
		"CREATE INDEX toxic_combination_finding_scope_id IF NOT EXISTS FOR (n:ToxicCombinationFinding) ON (n.scope_id)",
		"CREATE INDEX toxic_combination_finding_account_id IF NOT EXISTS FOR (n:ToxicCombinationFinding) ON (n.account_id)",
		"CREATE INDEX toxic_combination_finding_severity IF NOT EXISTS FOR (n:ToxicCombinationFinding) ON (n.severity)",
		"CREATE INDEX toxic_combination_finding_host_uid IF NOT EXISTS FOR (n:ToxicCombinationFinding) ON (n.host_uid)",
		"CREATE INDEX ssm_host_application_instance_id IF NOT EXISTS FOR (n:SSMHostApplication) ON (n.instance_id)",
		"CREATE INDEX ssm_host_platform_instance_id IF NOT EXISTS FOR (n:SSMHostPlatform) ON (n.instance_id)",
	}
	for _, backend := range []SchemaBackend{SchemaBackendNeo4j, SchemaBackendNornicDB} {
		statements, err := SchemaStatementsForBackend(backend)
		if err != nil {
			t.Fatalf("SchemaStatementsForBackend(%q) error = %v", backend, err)
		}
		for _, stmt := range want {
			if !slices.Contains(statements, stmt) {
				t.Fatalf("%s schema missing %q", backend, stmt)
			}
		}
	}
}
