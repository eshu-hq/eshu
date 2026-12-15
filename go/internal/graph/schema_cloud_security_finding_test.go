// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
)

func TestCloudSecurityFindingSchemaConstraintIndexesAndEdgeType(t *testing.T) {
	t.Parallel()

	if edgetype.Affects != "AFFECTS" {
		t.Fatalf("edgetype.Affects = %q, want AFFECTS", edgetype.Affects)
	}
	if !HasUIDUniquenessConstraint("CloudSecurityFinding") {
		t.Fatal("HasUIDUniquenessConstraint(CloudSecurityFinding) = false, want true")
	}
	if !HasUIDUniquenessConstraint("ResourceVulnerabilityPosture") {
		t.Fatal("HasUIDUniquenessConstraint(ResourceVulnerabilityPosture) = false, want true")
	}
	if !HasUIDUniquenessConstraint("TrustedAdvisorCheck") {
		t.Fatal("HasUIDUniquenessConstraint(TrustedAdvisorCheck) = false, want true")
	}

	want := []string{
		"CREATE CONSTRAINT cloud_security_finding_uid_unique IF NOT EXISTS FOR (n:CloudSecurityFinding) REQUIRE n.uid IS UNIQUE",
		"CREATE INDEX cloud_security_finding_scope_id IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.scope_id)",
		"CREATE INDEX cloud_security_finding_account_id IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.account_id)",
		"CREATE INDEX cloud_security_finding_severity_label IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.severity_label)",
		"CREATE INDEX cloud_security_finding_source_service IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.source_service)",
		"CREATE INDEX cloud_security_finding_category IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.category)",
		"CREATE INDEX cloud_security_finding_record_state IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.record_state)",
		"CREATE INDEX cloud_security_finding_dedup_key IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.dedup_key)",
		"CREATE INDEX cloud_security_finding_finding_type IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.finding_type)",
		"CREATE INDEX cloud_security_finding_cve_id IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.cve_id)",
		"CREATE INDEX cloud_security_finding_last_seen_at IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.last_seen_at)",
		"CREATE INDEX cloud_security_finding_first_seen_at IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.first_seen_at)",
		"CREATE INDEX cloud_security_finding_actor_remote_ip IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.actor_remote_ip)",
		"CREATE INDEX cloud_security_finding_actor_principal_arn IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.actor_principal_arn)",
		"CREATE INDEX cloud_security_finding_actor_access_key_id IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.actor_access_key_id)",
		"CREATE INDEX cloud_security_finding_actor_role_session_name IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.actor_role_session_name)",
		"CREATE INDEX cloud_security_finding_is_sample IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.is_sample)",
		"CREATE INDEX cloud_security_finding_finding_arn IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.finding_arn)",
		"CREATE INDEX cloud_security_finding_finding_id IF NOT EXISTS FOR (n:CloudSecurityFinding) ON (n.finding_id)",
		"CREATE CONSTRAINT resource_vulnerability_posture_uid_unique IF NOT EXISTS FOR (n:ResourceVulnerabilityPosture) REQUIRE n.uid IS UNIQUE",
		"CREATE INDEX resource_vulnerability_posture_scope_id IF NOT EXISTS FOR (n:ResourceVulnerabilityPosture) ON (n.scope_id)",
		"CREATE INDEX resource_vulnerability_posture_account_id IF NOT EXISTS FOR (n:ResourceVulnerabilityPosture) ON (n.account_id)",
		"CREATE INDEX resource_vulnerability_posture_image_digest IF NOT EXISTS FOR (n:ResourceVulnerabilityPosture) ON (n.image_digest)",
		"CREATE CONSTRAINT trusted_advisor_check_uid_unique IF NOT EXISTS FOR (n:TrustedAdvisorCheck) REQUIRE n.uid IS UNIQUE",
		"CREATE INDEX trusted_advisor_check_scope_id IF NOT EXISTS FOR (n:TrustedAdvisorCheck) ON (n.scope_id)",
		"CREATE INDEX trusted_advisor_check_account_id IF NOT EXISTS FOR (n:TrustedAdvisorCheck) ON (n.account_id)",
		"CREATE INDEX trusted_advisor_check_dedup_key IF NOT EXISTS FOR (n:TrustedAdvisorCheck) ON (n.dedup_key)",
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
