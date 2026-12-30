// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"reflect"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
)

func TestSchemaStatementsContainCloudActionIDConstraint(t *testing.T) {
	t.Parallel()

	stmts := SchemaStatements()
	assertContainsStatement(t, stmts, "CREATE CONSTRAINT cloud_action_id IF NOT EXISTS FOR (a:CloudAction) REQUIRE a.id IS UNIQUE")
}

// TestSchemaIndexesIncludeCloudAndDNSLookupIndexes pins the additive secondary
// indexes for #12222 so deployed-infrastructure repository trace and DNS
// reverse-lookup queries execute as indexed seeks rather than label scans.
func TestSchemaIndexesIncludeCloudAndDNSLookupIndexes(t *testing.T) {
	t.Parallel()

	wants := []struct {
		stmt  string
		label string
		props []string
	}{
		{
			stmt:  "CREATE INDEX cloud_resource_owning_repo_id IF NOT EXISTS FOR (r:CloudResource) ON (r.owning_repo_id)",
			label: "CloudResource",
			props: []string{"owning_repo_id"},
		},
		{
			stmt:  "CREATE INDEX cloud_resource_running_image_digest IF NOT EXISTS FOR (r:CloudResource) ON (r.running_image_digest)",
			label: "CloudResource",
			props: []string{"running_image_digest"},
		},
		{
			stmt:  "CREATE INDEX dns_record_owning_repo_id IF NOT EXISTS FOR (d:DNSRecord) ON (d.owning_repo_id)",
			label: "DNSRecord",
			props: []string{"owning_repo_id"},
		},
		{
			stmt:  "CREATE INDEX dns_record_normalized_record_name IF NOT EXISTS FOR (d:DNSRecord) ON (d.normalized_record_name)",
			label: "DNSRecord",
			props: []string{"normalized_record_name"},
		},
		{
			stmt:  "CREATE INDEX dns_record_record_name IF NOT EXISTS FOR (d:DNSRecord) ON (d.record_name)",
			label: "DNSRecord",
			props: []string{"record_name"},
		},
	}

	allStmts := SchemaStatements()
	byLabel := SchemaIndexKeysByLabel()
	for _, want := range wants {
		if !slices.Contains(allStmts, want.stmt) {
			t.Errorf("SchemaStatements() missing %q", want.stmt)
		}
		for _, backend := range []SchemaBackend{SchemaBackendNeo4j} {
			stmts, err := SchemaStatementsForBackend(backend)
			if err != nil {
				t.Fatalf("SchemaStatementsForBackend(%q) error = %v, want nil", backend, err)
			}
			if !slices.Contains(stmts, want.stmt) {
				t.Errorf("SchemaStatementsForBackend(%q) missing %q", backend, want.stmt)
			}
		}
		found := false
		for _, props := range byLabel[want.label] {
			if reflect.DeepEqual(props, want.props) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("SchemaIndexKeysByLabel()[%q] = %v, want %v entry", want.label, byLabel[want.label], want.props)
		}
	}

	const redundantDNSIDIndex = "CREATE INDEX dns_record_id IF NOT EXISTS FOR (d:DNSRecord) ON (d.id)"
	if slices.Contains(allStmts, redundantDNSIDIndex) {
		t.Errorf("SchemaStatements() must not contain redundant %q (shadows d_n_s_record_uid_unique on Neo4j)", redundantDNSIDIndex)
	}
	for _, backend := range []SchemaBackend{SchemaBackendNeo4j} {
		stmts, err := SchemaStatementsForBackend(backend)
		if err != nil {
			t.Fatalf("SchemaStatementsForBackend(%q) error = %v, want nil", backend, err)
		}
		if slices.Contains(stmts, redundantDNSIDIndex) {
			t.Errorf("SchemaStatementsForBackend(%q) must not contain redundant %q", backend, redundantDNSIDIndex)
		}
	}
	for _, props := range byLabel["DNSRecord"] {
		if reflect.DeepEqual(props, []string{"id"}) {
			t.Errorf("SchemaIndexKeysByLabel()[%q] = %v, must not index non-canonical id beside uid constraint", "DNSRecord", byLabel["DNSRecord"])
		}
	}
}

func TestSchemaStatementsContainsCloudResourceSchema(t *testing.T) {
	t.Parallel()

	stmts := SchemaStatements()

	expected := []string{
		"CREATE CONSTRAINT cloud_resource_uid_unique IF NOT EXISTS FOR (n:CloudResource) REQUIRE n.uid IS UNIQUE",
		"CREATE INDEX cloud_resource_arn IF NOT EXISTS FOR (r:CloudResource) ON (r.arn)",
		"CREATE INDEX cloud_resource_resource_id IF NOT EXISTS FOR (r:CloudResource) ON (r.resource_id)",
		"CREATE INDEX cloud_resource_type IF NOT EXISTS FOR (r:CloudResource) ON (r.resource_type)",
		"CREATE INDEX cloud_resource_name IF NOT EXISTS FOR (r:CloudResource) ON (r.name)",
	}
	for _, want := range expected {
		assertContainsStatement(t, stmts, want)
	}
}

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
	for _, backend := range []SchemaBackend{SchemaBackendNeo4j} {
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

func TestDNSRecordSchemaConstraintAndIndexLandOnBothBackends(t *testing.T) {
	t.Parallel()

	const wantConstraint = "CREATE CONSTRAINT d_n_s_record_uid_unique IF NOT EXISTS FOR (n:DNSRecord) REQUIRE n.uid IS UNIQUE"
	const wantIndex = "CREATE INDEX dns_record_scope_id IF NOT EXISTS FOR (d:DNSRecord) ON (d.scope_id)"
	for _, backend := range []SchemaBackend{SchemaBackendNeo4j} {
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

func TestSchemaStatementsContainExternalPrincipalSchema(t *testing.T) {
	t.Parallel()

	stmts := SchemaStatements()
	assertContainsStatement(t, stmts, "CREATE CONSTRAINT external_principal_uid_unique IF NOT EXISTS FOR (n:ExternalPrincipal) REQUIRE n.uid IS UNIQUE")
}

func TestIAMWildcardScopeSchemaConstraintAndIndexLandOnBothBackends(t *testing.T) {
	t.Parallel()

	const wantConstraint = "CREATE CONSTRAINT i_a_m_wildcard_scope_uid_unique IF NOT EXISTS FOR (n:IAMWildcardScope) REQUIRE n.uid IS UNIQUE"
	const wantIndex = "CREATE INDEX iam_wildcard_scope_scope_id IF NOT EXISTS FOR (n:IAMWildcardScope) ON (n.scope_id)"
	for _, backend := range []SchemaBackend{SchemaBackendNeo4j} {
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

// TestSchemaStatementsContainsCidrBlockSchema asserts the CidrBlock canonical
// node (issue #1135 PR2a) receives a uid uniqueness constraint and the cidr
// lookup index that backs internet-exposure reads and the later ALLOWS_INGRESS
// edge join (PR2b).
func TestSchemaStatementsContainsCidrBlockSchema(t *testing.T) {
	t.Parallel()

	stmts := SchemaStatements()

	expected := []string{
		"CREATE CONSTRAINT cidr_block_uid_unique IF NOT EXISTS FOR (n:CidrBlock) REQUIRE n.uid IS UNIQUE",
		"CREATE INDEX cidr_block_cidr IF NOT EXISTS FOR (c:CidrBlock) ON (c.cidr)",
		"CREATE INDEX cidr_block_is_internet IF NOT EXISTS FOR (c:CidrBlock) ON (c.is_internet)",
	}
	for _, want := range expected {
		assertContainsStatement(t, stmts, want)
	}
}

// TestSchemaStatementsContainsPrefixListSchema asserts the PrefixList canonical
// node (issue #1135 PR2a) receives a uid uniqueness constraint and the
// prefix_list_id lookup index that backs the later edge join (PR2b).
func TestSchemaStatementsContainsPrefixListSchema(t *testing.T) {
	t.Parallel()

	stmts := SchemaStatements()

	expected := []string{
		"CREATE CONSTRAINT prefix_list_uid_unique IF NOT EXISTS FOR (n:PrefixList) REQUIRE n.uid IS UNIQUE",
		"CREATE INDEX prefix_list_prefix_list_id IF NOT EXISTS FOR (p:PrefixList) ON (p.prefix_list_id)",
	}
	for _, want := range expected {
		assertContainsStatement(t, stmts, want)
	}
}

// TestSchemaStatementsContainsSecurityGroupRuleSchema asserts the
// :SecurityGroupRule canonical node (issue #1135 PR2b, Option D) receives a uid
// uniqueness constraint and the direction / is_internet lookup indexes that back
// internet-exposure reads and per-direction reachability fan-out. The uid
// constraint is the idempotency guarantee for the port-precise rule MERGE.
func TestSchemaStatementsContainsSecurityGroupRuleSchema(t *testing.T) {
	t.Parallel()

	stmts := SchemaStatements()

	expected := []string{
		"CREATE CONSTRAINT security_group_rule_uid_unique IF NOT EXISTS FOR (n:SecurityGroupRule) REQUIRE n.uid IS UNIQUE",
		"CREATE INDEX security_group_rule_direction IF NOT EXISTS FOR (r:SecurityGroupRule) ON (r.direction)",
		"CREATE INDEX security_group_rule_is_internet IF NOT EXISTS FOR (r:SecurityGroupRule) ON (r.is_internet)",
	}
	for _, want := range expected {
		assertContainsStatement(t, stmts, want)
	}
}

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
	for _, backend := range []SchemaBackend{SchemaBackendNeo4j} {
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
