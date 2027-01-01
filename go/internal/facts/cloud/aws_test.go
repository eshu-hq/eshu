// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts/contract"
)

func TestAWSFactKindRegistry(t *testing.T) {
	kinds := AWSFactKinds()
	want := []string{
		AWSResourceFactKind,
		AWSRelationshipFactKind,
		AWSTagObservationFactKind,
		AWSDNSRecordFactKind,
		AWSImageReferenceFactKind,
		AWSSecurityGroupRuleFactKind,
		AWSIAMPermissionFactKind,
		AWSResourcePolicyPermissionFactKind,
		AWSWarningFactKind,
		AWSServiceAttemptFactKind,
		AWSCloudTrailActivitySummaryFactKind,
	}
	if len(kinds) != len(want) {
		t.Fatalf("len(AWSFactKinds()) = %d, want %d", len(kinds), len(want))
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("AWSFactKinds()[%d] = %q, want %q", i, kinds[i], want[i])
		}
		version, ok := AWSSchemaVersion(kinds[i])
		if !ok {
			t.Fatalf("AWSSchemaVersion(%q) ok = false", kinds[i])
		}
		if version != "1.0.0" {
			t.Fatalf("AWSSchemaVersion(%q) = %q, want 1.0.0", kinds[i], version)
		}
	}

	kinds[0] = "mutated"
	if got := AWSFactKinds()[0]; got != AWSResourceFactKind {
		t.Fatalf("AWSFactKinds returned mutable backing slice, got first kind %q", got)
	}
}

func TestAWSDNSRecordFamilyDeclaration(t *testing.T) {
	for _, kind := range AWSFamilyDeclaration.Kinds {
		if kind.Kind != AWSDNSRecordFactKind {
			continue
		}
		if kind.ReducerDomain != "dns_record_materialization" || kind.ProjectionHook != "dns_record_materialization" || kind.ReadSurface != "GET /api/v0/cloud/dns-records" || kind.Disposition != "" {
			t.Fatalf("AWSFamilyDeclaration aws_dns_record = %+v", kind)
		}
		return
	}
	t.Fatalf("AWSFamilyDeclaration missing %q", AWSDNSRecordFactKind)
}

// aws_warning has a reducer binding (reducer/security/finding), so it must not
// also carry a no-reducer disposition.
func TestAWSWarningFamilyDeclarationReducerConsumed(t *testing.T) {
	t.Parallel()

	for _, kind := range AWSFamilyDeclaration.Kinds {
		if kind.Kind != AWSWarningFactKind {
			continue
		}
		if kind.PayloadSchema != "github.com/eshu-hq/eshu-sdk/factschema/schema/aws_warning.v1.schema.json" {
			t.Fatalf("aws_warning PayloadSchema = %q, want github.com/eshu-hq/eshu-sdk/factschema/schema/aws_warning.v1.schema.json", kind.PayloadSchema)
		}
		if kind.Disposition != "" || kind.NoReducerReason != "" || kind.NoReducerEvidence != "" {
			t.Fatalf("aws_warning still declares a no-reducer disposition: %+v", kind)
		}
		return
	}
	t.Fatalf("AWSFamilyDeclaration missing %q", AWSWarningFactKind)
}

// aws_service_attempt has a reducer binding (reducer/security/finding), so it
// must not carry a no-reducer disposition.
func TestAWSServiceAttemptFamilyDeclarationReducerConsumed(t *testing.T) {
	t.Parallel()

	for _, kind := range AWSFamilyDeclaration.Kinds {
		if kind.Kind != AWSServiceAttemptFactKind {
			continue
		}
		if kind.PayloadSchema != "github.com/eshu-hq/eshu-sdk/factschema/schema/aws_service_attempt.v1.schema.json" {
			t.Fatalf("aws_service_attempt PayloadSchema = %q, want github.com/eshu-hq/eshu-sdk/factschema/schema/aws_service_attempt.v1.schema.json", kind.PayloadSchema)
		}
		if kind.Disposition != "" || kind.NoReducerReason != "" || kind.NoReducerEvidence != "" {
			t.Fatalf("aws_service_attempt still declares a no-reducer disposition: %+v", kind)
		}
		return
	}
	t.Fatalf("AWSFamilyDeclaration missing %q", AWSServiceAttemptFactKind)
}

func TestAWSCloudTrailActivitySummaryFamilyDeclarationReadOnly(t *testing.T) {
	t.Parallel()

	for _, kind := range AWSFamilyDeclaration.Kinds {
		if kind.Kind != AWSCloudTrailActivitySummaryFactKind {
			continue
		}
		if kind.PayloadSchema != "github.com/eshu-hq/eshu-sdk/factschema/schema/aws_cloudtrail_activity_summary.v1.schema.json" {
			t.Fatalf("PayloadSchema = %q, want github.com/eshu-hq/eshu-sdk/factschema/schema/aws_cloudtrail_activity_summary.v1.schema.json", kind.PayloadSchema)
		}
		if kind.ReadSurface != "GET /api/v0/security/cloudtrail/activity" {
			t.Fatalf("ReadSurface = %q, want GET /api/v0/security/cloudtrail/activity", kind.ReadSurface)
		}
		if kind.Disposition != "read_only" {
			t.Fatalf("Disposition = %q, want read_only", kind.Disposition)
		}
		return
	}
	t.Fatalf("AWSFamilyDeclaration missing %q", AWSCloudTrailActivitySummaryFactKind)
}

// TestCloudUnconsumedKindsCiteRetiredDisclosureLedger pins the #13258
// evidence rewrite across the AWS, Azure, and Terraform-state families:
// each unconsumed kind cites the no-consumer search (Terraform kinds keep
// the projector extractor note) instead of the retired internal/mcp
// kind-disclosure ledger.
func TestCloudUnconsumedKindsCiteRetiredDisclosureLedger(t *testing.T) {
	t.Parallel()

	const wantEvidence = "no-consumer search over reducer, projector, query, and storage trees; kind-disclosure ledger retired with internal/mcp (#13258)"
	const wantTerraformEvidence = wantEvidence + "; projector terraform-state extractor doc comment"
	cases := []struct {
		family   string
		kinds    []string
		evidence string
	}{
		{"AWS", []string{AWSTagObservationFactKind}, wantEvidence},
		{"Azure", []string{AzureCollectionWarningFactKind}, wantEvidence},
		{"TerraformState", []string{TerraformStateCandidateFactKind, TerraformStateWarningFactKind}, wantTerraformEvidence},
	}
	byFamily := map[string]map[string][2]string{
		"AWS":            {},
		"Azure":          {},
		"TerraformState": {},
	}
	for _, k := range AWSFamilyDeclaration.Kinds {
		byFamily["AWS"][k.Kind] = [2]string{string(k.Disposition), k.NoReducerEvidence}
	}
	for _, k := range AzureFamilyDeclaration.Kinds {
		byFamily["Azure"][k.Kind] = [2]string{string(k.Disposition), k.NoReducerEvidence}
	}
	for _, k := range TerraformStateFamilyDeclaration.Kinds {
		byFamily["TerraformState"][k.Kind] = [2]string{string(k.Disposition), k.NoReducerEvidence}
	}
	for _, tc := range cases {
		for _, want := range tc.kinds {
			got, ok := byFamily[tc.family][want]
			if !ok {
				t.Errorf("%s family declaration missing %q", tc.family, want)
				continue
			}
			if got[0] != "unconsumed" {
				t.Errorf("%s %s Disposition = %q, want unconsumed", tc.family, want, got[0])
			}
			if got[1] != tc.evidence {
				t.Errorf("%s %s NoReducerEvidence = %q, want %q", tc.family, want, got[1], tc.evidence)
			}
		}
	}
}

func TestAWSCloudTrailReadOnlyEvidenceDoesNotCiteRetiredLeafPackages(t *testing.T) {
	t.Parallel()

	for _, k := range AWSFamilyDeclaration.Kinds {
		if k.Kind != "aws_cloudtrail_activity_summary" {
			continue
		}
		if k.Disposition != "read_only" {
			t.Fatalf("Disposition = %q, want read_only", k.Disposition)
		}
		if strings.Contains(k.NoReducerEvidence, "storage/postgres/security/cloudtrail") ||
			strings.Contains(k.NoReducerEvidence, "query/security/cloudtrail") {
			t.Fatalf("NoReducerEvidence still cites retired in-tree leaf packages: %q", k.NoReducerEvidence)
		}
		if !strings.Contains(k.NoReducerEvidence, "eshu-api") {
			t.Fatalf("NoReducerEvidence = %q, want eshu-api ownership reference", k.NoReducerEvidence)
		}
		return
	}
	t.Fatal("AWSFamilyDeclaration missing aws_cloudtrail_activity_summary")
}

func TestAWSTagObservationCarriesPendingSDKBumpDisposition(t *testing.T) {
	t.Parallel()

	for _, k := range AWSFamilyDeclaration.Kinds {
		if k.Kind != AWSTagObservationFactKind {
			continue
		}
		if k.PayloadSchemaDisposition != contract.PayloadSchemaPendingSDKBump || !strings.Contains(k.PayloadSchemaReason, "factschema@v0.4.0") {
			t.Fatalf("%s PayloadSchemaDisposition=%q Reason=%q, want %q citing factschema@v0.4.0", k.Kind, k.PayloadSchemaDisposition, k.PayloadSchemaReason, contract.PayloadSchemaPendingSDKBump)
		}
		return
	}
	t.Fatalf("AWSFamilyDeclaration missing %q", AWSTagObservationFactKind)
}
