// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	documentationv1 "github.com/eshu-hq/eshu/sdk/go/factschema/documentation/v1"
	gcpv1 "github.com/eshu-hq/eshu/sdk/go/factschema/gcp/v1"
	workitemv1 "github.com/eshu-hq/eshu/sdk/go/factschema/workitem/v1"
)

// plaintextAdditiveFields lists, per existing schema file, the optional
// structural fields eshu-hq/eshu-sdk#111 adds. Each must appear in the schema's
// properties, accept JSON null, and stay out of "required", so payloads from
// older collectors keep validating.
var plaintextAdditiveFields = map[string][]string{
	"gcp_dns_record.v1.schema.json":             {"record_name", "targets"},
	"gcp_iam_policy_observation.v1.schema.json": {"member_principals"},
	"gcp_image_reference.v1.schema.json":        {"source_kind", "workload_name"},
	"vault_auth_mount.v1.schema.json":           {"mount_path", "namespace", "accessor", "description"},
	"vault_auth_role.v1.schema.json": {
		"mount_path", "role_name", "auth_method", "namespace", "vault_cluster_id",
		"policy_names", "bound_service_accounts", "bound_namespaces", "bound_aws_arns",
		"bound_gcp_service_accounts", "bound_audiences", "bound_claims_keys", "alias_name_source",
	},
	"vault_acl_policy.v1.schema.json": {"policy_name", "namespace", "vault_cluster_id", "rule_count"},
	"vault_secret_engine_mount.v1.schema.json": {
		"mount_path", "engine_type", "engine_version", "namespace", "accessor",
		"description", "configured_roles",
	},
	"vault_kv_metadata.v1.schema.json": {
		"mount_path", "kv_path", "namespace", "vault_cluster_id", "current_version",
		"max_versions", "cas_required", "custom_metadata_keys",
	},
	"vault_identity_entity.v1.schema.json": {"entity_id", "entity_name", "namespace", "policy_names", "group_ids"},
	"vault_identity_alias.v1.schema.json":  {"alias_name", "mount_accessor", "mount_path", "namespace"},
	"work_item.record.v1.schema.json": {
		"priority", "resolution", "labels", "components", "fix_versions", "parent_key",
		"epic_key", "sprint_name", "sprint_state", "subtask_keys", "issue_links",
	},
	"work_item.external_link.v1.schema.json": {
		"commit_sha", "branch_name", "pull_request_url", "sanitized_url",
		"repository_url", "link_source",
	},
	"documentation_document.v1.schema.json": {"document_class", "ancestors", "space_key", "version_author_id"},
	"documentation_section.v1.schema.json":  {"heading_level"},
	"documentation_link.v1.schema.json":     {"macro_type", "anchor_text"},
}

func TestPlaintextAdditiveFieldsAreOptionalAndNullable(t *testing.T) {
	t.Parallel()

	for file, fields := range plaintextAdditiveFields {
		t.Run(file, func(t *testing.T) {
			t.Parallel()
			for _, dir := range []string{"schema", filepath.Join("fixturepack", "schema")} {
				raw, err := os.ReadFile(filepath.Join(dir, file))
				if err != nil {
					t.Fatalf("read %s/%s: %v", dir, file, err)
				}
				var schema struct {
					Required   []string                  `json:"required"`
					Properties map[string]map[string]any `json:"properties"`
				}
				if err := json.Unmarshal(raw, &schema); err != nil {
					t.Fatalf("unmarshal %s/%s: %v", dir, file, err)
				}
				for _, field := range fields {
					prop, ok := schema.Properties[field]
					if !ok {
						t.Fatalf("%s/%s has no property %q", dir, file, field)
					}
					for _, name := range schema.Required {
						if name == field {
							t.Fatalf("%s/%s requires additive field %q", dir, file, field)
						}
					}
					if !typeAcceptsNull(prop["type"]) {
						t.Fatalf("%s/%s property %q type = %v, want it to accept null", dir, file, field, prop["type"])
					}
				}
			}
		})
	}
}

func TestGCPPlaintextFieldsRoundTripAndBackwardCompat(t *testing.T) {
	t.Parallel()

	record := gcpv1.DNSRecord{
		ManagedZoneFullResourceName: "//dns.googleapis.com/projects/demo-proj/managedZones/demo-zone",
		RecordType:                  "CNAME",
		RecordNameFingerprint:       "fp:record-name:abc123",
		TargetFingerprints:          []string{"fp:target:def456"},
		RecordName:                  plainPtr("api.example.internal."),
		Targets:                     []string{"lb.example.internal."},
	}
	assertVaultRoundTrip(t, record, EncodeGCPDNSRecord, DecodeGCPDNSRecord)

	observation := gcpv1.IAMPolicyObservation{
		FullResourceName: "//cloudresourcemanager.googleapis.com/projects/demo-proj",
		AssetType:        "cloudresourcemanager.googleapis.com/Project",
		Role:             "roles/storage.admin",
		Members:          []map[string]string{{"member_class": "serviceAccount", "member_fingerprint": "fp:member:1"}},
		MemberPrincipals: []string{
			"serviceAccount:deployer@demo-proj.iam.gserviceaccount.com",
			"principalSet://iam.googleapis.com/projects/1/locations/global/workloadIdentityPools/ci/*",
		},
	}
	assertVaultRoundTrip(t, observation, EncodeGCPIAMPolicyObservation, DecodeGCPIAMPolicyObservation)

	reference := gcpv1.ImageReference{
		OwningFullResourceName: "//run.googleapis.com/projects/demo/locations/us-central1/services/api",
		TagDigestConfidence:    "digest",
		ImageDigest:            plainPtr("sha256:111"),
		SourceKind:             plainPtr("cloud_run"),
		WorkloadName:           plainPtr("api"),
	}
	assertVaultRoundTrip(t, reference, EncodeGCPImageReference, DecodeGCPImageReference)

	oldRecord, err := DecodeGCPDNSRecord(fixturePayloadEnvelope(t, "gcp_dns_record.valid.json"))
	if err != nil || oldRecord.RecordName != nil || oldRecord.Targets != nil {
		t.Fatalf("old gcp_dns_record: err=%v record_name=%v targets=%v", err, oldRecord.RecordName, oldRecord.Targets)
	}
	oldObservation, err := DecodeGCPIAMPolicyObservation(fixturePayloadEnvelope(t, "gcp_iam_policy_observation.valid.json"))
	if err != nil || oldObservation.MemberPrincipals != nil || len(oldObservation.Members) == 0 {
		t.Fatalf("old gcp_iam_policy_observation: err=%v %#v", err, oldObservation)
	}
	oldReference, err := DecodeGCPImageReference(fixturePayloadEnvelope(t, "gcp_image_reference.valid.json"))
	if err != nil || oldReference.SourceKind != nil {
		t.Fatalf("old gcp_image_reference: err=%v %#v", err, oldReference)
	}
}

func TestWorkItemPlaintextFieldsRoundTripAndBackwardCompat(t *testing.T) {
	t.Parallel()

	record := workitemv1.WorkItemRecord{
		Provider:           "jira_cloud",
		ProviderWorkItemID: "10001",
		WorkItemKey:        "OPS-123",
		Summary:            plainPtr("Rotate payments ingress certificate"),
		ProjectName:        plainPtr("Operations"),
		SourceURL:          plainPtr("https://example.atlassian.net/browse/OPS-123"),
		Priority:           plainPtr("High"),
		Resolution:         plainPtr("Done"),
		Labels:             []string{"payments", "tls"},
		Components:         []string{"ingress"},
		FixVersions:        []string{"2026.12"},
		ParentKey:          plainPtr("OPS-100"),
		EpicKey:            plainPtr("OPS-90"),
		SprintName:         plainPtr("Ops Sprint 42"),
		SprintState:        plainPtr("active"),
		SubtaskKeys:        []string{"OPS-124", "OPS-125"},
		IssueLinks: []workitemv1.WorkItemIssueLink{{
			LinkType:          plainPtr("Blocks"),
			Direction:         plainPtr("outward"),
			TargetWorkItemKey: plainPtr("OPS-130"),
			TargetSummary:     plainPtr("Deploy new ingress controller"),
		}},
	}
	assertVaultRoundTrip(t, record, EncodeWorkItemRecord, DecodeWorkItemRecord)

	link := workitemv1.WorkItemExternalLink{
		Provider:       "jira_cloud",
		Title:          plainPtr("Fix ingress certificate rotation"),
		URL:            plainPtr("https://github.com/eshu-hq/eshu/pull/12"),
		CommitSHA:      plainPtr("0123456789abcdef0123456789abcdef01234567"),
		BranchName:     plainPtr("fix/ingress-cert"),
		PullRequestURL: plainPtr("https://github.com/eshu-hq/eshu/pull/12"),
		SanitizedURL:   plainPtr("https://github.com/eshu-hq/eshu/pull/12"),
		RepositoryURL:  plainPtr("https://github.com/eshu-hq/eshu"),
		LinkSource:     plainPtr("dev_status"),
	}
	assertVaultRoundTrip(t, link, EncodeWorkItemExternalLink, DecodeWorkItemExternalLink)

	oldRecord, err := DecodeWorkItemRecord(fixturePayloadEnvelope(t, "work_item.record.valid.json"))
	if err != nil || oldRecord.Priority != nil || oldRecord.IssueLinks != nil {
		t.Fatalf("old work_item.record: err=%v %#v", err, oldRecord)
	}
	oldLink, err := DecodeWorkItemExternalLink(fixturePayloadEnvelope(t, "work_item.external_link.valid.json"))
	if err != nil || oldLink.CommitSHA != nil || oldLink.SanitizedURL != nil {
		t.Fatalf("old work_item.external_link: err=%v %#v", err, oldLink)
	}
}

// TestWorkItemStructsDeclareNoEmailFields locks the Jira privacy rule: the
// work-item contract never models a personal email address.
func TestWorkItemStructsDeclareNoEmailFields(t *testing.T) {
	t.Parallel()

	for _, typ := range []reflect.Type{
		reflect.TypeOf(workitemv1.WorkItemRecord{}),
		reflect.TypeOf(workitemv1.WorkItemExternalLink{}),
		reflect.TypeOf(workitemv1.WorkItemTransition{}),
	} {
		for _, key := range jsonKeysOf(typ) {
			if strings.Contains(key, "email") || strings.Contains(key, "mail_address") {
				t.Fatalf("%s declares %q; work-item payloads must not carry email addresses", typ.Name(), key)
			}
		}
	}
}

func TestDocumentationPlaintextFieldsRoundTripAndBackwardCompat(t *testing.T) {
	t.Parallel()

	document := documentationv1.Document{
		DocumentID:      "doc-1",
		Title:           plainPtr("Payments runbook"),
		DocumentClass:   plainPtr("runbook"),
		Ancestors:       []string{"123", "456"},
		SpaceKey:        plainPtr("OPS"),
		VersionAuthorID: plainPtr("557058:0f1e2d3c"),
	}
	assertVaultRoundTrip(t, document, EncodeDocumentationDocument, DecodeDocumentationDocument)

	section := documentationv1.Section{
		DocumentID:   "doc-1",
		RevisionID:   "rev-1",
		SectionID:    "sec-1",
		HeadingText:  plainPtr("Rollback"),
		HeadingLevel: plainPtr(2),
	}
	assertVaultRoundTrip(t, section, EncodeDocumentationSection, DecodeDocumentationSection)

	link := documentationv1.Link{
		DocumentID: "doc-1",
		LinkID:     "link-1",
		TargetURI:  "https://github.com/eshu-hq/eshu",
		MacroType:  plainPtr("jira"),
		AnchorText: plainPtr("eshu repository"),
	}
	assertVaultRoundTrip(t, link, EncodeDocumentationLink, DecodeDocumentationLink)

	oldDocument, err := DecodeDocumentationDocument(fixturePayloadEnvelope(t, "documentation_document.valid.json"))
	if err != nil || oldDocument.DocumentClass != nil || oldDocument.Ancestors != nil {
		t.Fatalf("old documentation_document: err=%v %#v", err, oldDocument)
	}
	oldSection, err := DecodeDocumentationSection(fixturePayloadEnvelope(t, "documentation_section.valid.json"))
	if err != nil || oldSection.HeadingLevel != nil {
		t.Fatalf("old documentation_section: err=%v %#v", err, oldSection)
	}
	oldLink, err := DecodeDocumentationLink(fixturePayloadEnvelope(t, "documentation_link.valid.json"))
	if err != nil || oldLink.MacroType != nil || oldLink.AnchorText != nil {
		t.Fatalf("old documentation_link: err=%v %#v", err, oldLink)
	}
}

func TestDocumentationSectionHeadingLevelRejectsNonInteger(t *testing.T) {
	t.Parallel()

	_, err := DecodeDocumentationSection(Envelope{SchemaVersion: "1.1.0", Payload: map[string]any{
		"document_id": "doc-1", "revision_id": "rev-1", "section_id": "sec-1", "heading_level": "two",
	}})
	if err == nil {
		t.Fatal("DecodeDocumentationSection accepted a string heading_level")
	}
}
