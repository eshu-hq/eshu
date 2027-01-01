// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package component

import "testing"

func TestValidateAcceptsReviewedRulePackEntry(t *testing.T) {
	report := Validate(Index{
		APIVersion: indexAPIVersion,
		Kind:       indexKind,
		Entries:    []Entry{validRulePackEntry()},
	})
	if !report.Valid {
		t.Fatalf("Validate() valid = false, issues = %+v", report.Issues)
	}
}

func TestValidateRejectsUnsignedRulePackEntry(t *testing.T) {
	entry := validRulePackEntry()
	entry.Provenance.Signature = "sigstore:pending"
	entry.CompatibilityBadge.SignatureStatus = SignatureStatusPending
	entry.CompatibilityBadge.ProvenanceStatus = ProvenanceStatusPending

	report := Validate(Index{
		APIVersion: indexAPIVersion,
		Kind:       indexKind,
		Entries:    []Entry{entry},
	})
	if report.Valid {
		t.Fatal("Validate() valid = true, want unsigned rule-pack rejection")
	}
	if !hasIssue(report.Issues, IssueMissingProvenanceSignature) {
		t.Fatalf("Validate() issues = %+v, want missing_provenance_signature", report.Issues)
	}
}

func TestValidateRejectsPublisherNamespaceSpoofRulePackEntry(t *testing.T) {
	entry := validRulePackEntry()
	entry.ComponentID = "evil.eshu-hq.x"
	entry.Publisher = "eshu-hq"

	report := Validate(Index{
		APIVersion: indexAPIVersion,
		Kind:       indexKind,
		Entries:    []Entry{entry},
	})
	if report.Valid {
		t.Fatal("Validate() valid = true, want publisher namespace spoof rejection")
	}
	if !hasIssue(report.Issues, IssueUngrantedNamespace) {
		t.Fatalf("Validate() issues = %+v, want ungranted_namespace", report.Issues)
	}
}

func TestValidateRejectsUngrantedNamespaceRulePackEntry(t *testing.T) {
	entry := validRulePackEntry()
	entry.ComponentID = "dev.other.rulepack.s3-logs"

	report := Validate(Index{
		APIVersion: indexAPIVersion,
		Kind:       indexKind,
		Entries:    []Entry{entry},
	})
	if report.Valid {
		t.Fatal("Validate() valid = true, want ungranted publisher namespace rejection")
	}
	if !hasIssue(report.Issues, IssueUngrantedNamespace) {
		t.Fatalf("Validate() issues = %+v, want ungranted_namespace", report.Issues)
	}
}

func TestValidateRejectsRevokedInstallableRulePackEntry(t *testing.T) {
	entry := validRulePackEntry()
	entry.Revocation.Revoked = true
	entry.Installable = true

	report := Validate(Index{
		APIVersion: indexAPIVersion,
		Kind:       indexKind,
		Entries:    []Entry{entry},
	})
	if report.Valid {
		t.Fatal("Validate() valid = true, want revoked installable rejection")
	}
	if !hasIssue(report.Issues, IssueRevokedInstallable) {
		t.Fatalf("Validate() issues = %+v, want revoked_installable", report.Issues)
	}
}

func TestValidateRejectsReservedReducerEntry(t *testing.T) {
	entry := validEntry()
	entry.ComponentType = "reducer"

	report := Validate(Index{
		APIVersion: indexAPIVersion,
		Kind:       indexKind,
		Entries:    []Entry{entry},
	})
	if report.Valid {
		t.Fatal("Validate() valid = true, want reserved reducer rejection")
	}
	if !hasIssue(report.Issues, IssueReservedComponentType) {
		t.Fatalf("Validate() issues = %+v, want reserved_component_type", report.Issues)
	}
}

func TestValidateRejectsBlankSchemaVersionRulePackEntry(t *testing.T) {
	entry := validRulePackEntry()
	entry.ConsumedFacts[0].SchemaVersions = []string{"1.0.0", "  "}

	report := Validate(Index{
		APIVersion: indexAPIVersion,
		Kind:       indexKind,
		Entries:    []Entry{entry},
	})
	if report.Valid {
		t.Fatal("Validate() valid = true, want blank schemaVersions rejection")
	}
	if !hasIssue(report.Issues, IssueMissingMetadata) {
		t.Fatalf("Validate() issues = %+v, want missing_metadata for blank schema version", report.Issues)
	}
}

func TestValidateRulePackMembershipIsDiscoveryOnly(t *testing.T) {
	report := Validate(Index{
		APIVersion: indexAPIVersion,
		Kind:       indexKind,
		Entries:    []Entry{validRulePackEntry()},
	})
	if !report.Valid {
		t.Fatalf("Validate() valid = false, issues = %+v", report.Issues)
	}
	// Index membership is advisory metadata. A valid report never installs,
	// enables, or grants runtime trust; those decisions stay in Policy.Verify.
}

func validRulePackEntry() Entry {
	entry := validEntry()
	entry.ComponentID = "dev.example.rulepack.s3-logs"
	entry.Publisher = "example"
	entry.ComponentType = "rule-pack"
	entry.CollectorKinds = nil
	entry.EmittedFacts = nil
	entry.ConsumedFacts = []FactClaim{{
		Kind:           "aws_resource",
		SchemaVersions: []string{"1.0.0"},
	}}
	entry.EmittedGraph = EmittedGraph{
		Nodes: []string{"S3Bucket"},
		Edges: []string{"LOGS_TO"},
	}
	entry.Conformance = ConformanceProof{
		SchemaVersion: "correlation-dsl",
		Status:        "passed",
		ProofURI:      "https://github.com/example/rule-pack/actions/runs/1",
	}
	entry.CompatibilityBadge.ConformanceProofURI = entry.Conformance.ProofURI
	entry.CompatibilityBadge.ConformanceStatus = "passed"
	entry.CompatibilityBadge.RuntimeProtocol = "correlation-dsl"
	entry.CompatibilityBadge.Adapter = "bundle"
	return entry
}
