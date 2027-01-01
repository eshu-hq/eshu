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

func TestValidateRejectsRulePackCollectorOnlyFieldsAndMalformedGraphIntents(t *testing.T) {
	cases := []struct {
		name      string
		mutate    func(*Entry)
		wantField string
		wantCode  IssueCode
	}{
		{
			name: "collectorKinds",
			mutate: func(e *Entry) {
				e.CollectorKinds = []string{"aws"}
			},
			wantField: "entries[0].collectorKinds",
			wantCode:  IssueUnsupportedComponentType,
		},
		{
			name: "emittedFacts",
			mutate: func(e *Entry) {
				e.EmittedFacts = []FactClaim{{Kind: "custom.fact", SchemaVersions: []string{"1.0.0"}}}
			},
			wantField: "entries[0].emittedFacts",
			wantCode:  IssueUnsupportedComponentType,
		},
		{
			name: "delimiter in node label",
			mutate: func(e *Entry) {
				e.EmittedGraph.Nodes = []string{"S3Bucket;evil=1"}
			},
			wantField: "entries[0].emittedGraph.nodes[0]",
			wantCode:  IssueUnsupportedComponentType,
		},
		{
			name: "untrimmed edge label",
			mutate: func(e *Entry) {
				e.EmittedGraph.Edges = []string{" LOGS_TO "}
			},
			wantField: "entries[0].emittedGraph.edges[0]",
			wantCode:  IssueUnsupportedComponentType,
		},
		{
			name: "blank finding label",
			mutate: func(e *Entry) {
				e.EmittedGraph.Findings = []string{"   "}
			},
			wantField: "entries[0].emittedGraph.findings[0]",
			wantCode:  IssueMissingMetadata,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			entry := validRulePackEntry()
			tc.mutate(&entry)
			report := Validate(Index{
				APIVersion: indexAPIVersion,
				Kind:       indexKind,
				Entries:    []Entry{entry},
			})
			if report.Valid {
				t.Fatalf("Validate() valid = true for %s, want rejection", tc.name)
			}
			matched := false
			for _, issue := range report.Issues {
				if issue.Code == tc.wantCode && issue.Field == tc.wantField {
					matched = true
					break
				}
			}
			if !matched {
				t.Fatalf("Validate() issues = %+v, want code=%q field=%q", report.Issues, tc.wantCode, tc.wantField)
			}
		})
	}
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

func TestValidateAcceptsRevokedRulePackWithPolicyResultRevoked(t *testing.T) {
	entry := validRulePackEntry()
	entry.Revocation.Revoked = true
	entry.Revocation.Reason = "superseded"
	entry.Installable = false
	entry.CompatibilityBadge.PolicyResult = PolicyResultRevoked

	report := Validate(Index{
		APIVersion: indexAPIVersion,
		Kind:       indexKind,
		Entries:    []Entry{entry},
	})
	if !report.Valid {
		t.Fatalf("Validate() valid = false, issues = %+v", report.Issues)
	}
}
