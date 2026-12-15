// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import "testing"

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
		if kind.PayloadSchema != "sdk/go/factschema/schema/aws_warning.v1.schema.json" {
			t.Fatalf("aws_warning PayloadSchema = %q, want sdk/go/factschema/schema/aws_warning.v1.schema.json", kind.PayloadSchema)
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
		if kind.PayloadSchema != "sdk/go/factschema/schema/aws_service_attempt.v1.schema.json" {
			t.Fatalf("aws_service_attempt PayloadSchema = %q, want sdk/go/factschema/schema/aws_service_attempt.v1.schema.json", kind.PayloadSchema)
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
		if kind.PayloadSchema != "sdk/go/factschema/schema/aws_cloudtrail_activity_summary.v1.schema.json" {
			t.Fatalf("PayloadSchema = %q, want sdk/go/factschema/schema/aws_cloudtrail_activity_summary.v1.schema.json", kind.PayloadSchema)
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
