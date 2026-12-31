// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

// TestCloudInventoryRecordPreservesExactInt64Attribute proves a >2^53 GCP
// attribute integer survives bounded attribute extraction exactly. Before
// the exact decode it arrived as a rounded float64; a decode switch without
// int64 scalar admission would drop it entirely.
func TestCloudInventoryRecordPreservesExactInt64Attribute(t *testing.T) {
	t.Parallel()

	const wantCount int64 = 9007199254740993
	gcpName := "//bigquery.googleapis.com/projects/p/datasets/d/tables/t"
	payload := []byte(`{
		"full_resource_name":"` + gcpName + `",
		"asset_type":"bigquery.googleapis.com/Table",
		"attributes":{"schema_field_count":9007199254740993}
	}`)
	record, ok := cloudInventoryRecordFromRow(cloud.GCPCloudResourceFactKind, gcpName, payload)
	if !ok {
		t.Fatal("cloudInventoryRecordFromRow() ok = false, want true")
	}
	if got, ok := record.Attributes["schema_field_count"].(int64); !ok || got != wantCount {
		t.Fatalf("Attributes[schema_field_count] = %T(%v), want int64(%d)",
			record.Attributes["schema_field_count"], record.Attributes["schema_field_count"], wantCount)
	}
}

// TestCloudIdentityPolicyRecordPreservesExactInt64Fingerprint proves a
// numeric principal_fingerprint above 2^53 renders exactly through the
// bounded string coercion instead of the float64 scientific form.
func TestCloudIdentityPolicyRecordPreservesExactInt64Fingerprint(t *testing.T) {
	t.Parallel()

	armID := "/subscriptions/sub-1/resourceGroups/rg/providers/Microsoft.Compute/virtualMachines/vm"
	payload := []byte(`{
		"identity_type":"system_assigned",
		"principal_fingerprint":9007199254740993
	}`)
	record, ok := cloudIdentityPolicyEvidenceRecordFromRow(
		cloud.AzureIdentityObservationFactKind, armID, "identity-stable-1", payload,
	)
	if !ok {
		t.Fatal("cloudIdentityPolicyEvidenceRecordFromRow() ok = false, want true")
	}
	if record.PrincipalFingerprint != "9007199254740993" {
		t.Fatalf("PrincipalFingerprint = %q, want %q", record.PrincipalFingerprint, "9007199254740993")
	}
}

// TestCloudResourceChangeRecordPreservesExactInt64Fingerprint proves a
// numeric actor_fingerprint above 2^53 renders exactly through the
// bounded string coercion.
func TestCloudResourceChangeRecordPreservesExactInt64Fingerprint(t *testing.T) {
	t.Parallel()

	armID := "/subscriptions/sub-1/resourceGroups/rg/providers/Microsoft.Compute/virtualMachines/vm"
	payload := []byte(`{
		"change_type":"updated",
		"change_time":"2026-06-16T10:30:00Z",
		"actor_fingerprint":9007199254740993
	}`)
	record, ok := cloudResourceChangeEvidenceRecordFromRow(
		cloud.AzureResourceChangeFactKind, armID, "change-stable-1", payload,
	)
	if !ok {
		t.Fatal("cloudResourceChangeEvidenceRecordFromRow() ok = false, want true")
	}
	if record.ActorFingerprint != "9007199254740993" {
		t.Fatalf("ActorFingerprint = %q, want %q", record.ActorFingerprint, "9007199254740993")
	}
}

// TestCloudTagRecordWithExactInt64Ballast proves a tag-observation payload
// carrying a >2^53 integer still yields its string tag fingerprints.
// Fingerprint values are strings by schema, so the pin is that this
// persisted-fact decode goes through the exact decoder without dropping
// the typed envelope.
func TestCloudTagRecordWithExactInt64Ballast(t *testing.T) {
	t.Parallel()

	armID := "/subscriptions/sub-1/resourceGroups/rg/providers/Microsoft.Compute/virtualMachines/vm"
	payload := []byte(`{
		"arm_resource_id":"` + armID + `",
		"normalized_resource_id":"` + armID + `",
		"resource_type":"Microsoft.Compute/virtualMachines",
		"exact_metric":9007199254740993,
		"tag_value_fingerprints":{"env":"az-env-marker","owner":"az-owner-marker"}
	}`)
	record, ok := cloudTagEvidenceRecordFromRow(cloud.AzureTagObservationFactKind, armID, payload)
	if !ok {
		t.Fatal("cloudTagEvidenceRecordFromRow() ok = false, want true")
	}
	if got := record.TagValueFingerprints["env"]; got != "az-env-marker" {
		t.Fatalf("TagValueFingerprints[env] = %q, want az-env-marker", got)
	}
	if got := record.TagValueFingerprints["owner"]; got != "az-owner-marker" {
		t.Fatalf("TagValueFingerprints[owner] = %q, want az-owner-marker", got)
	}
}

// TestCloudInventoryRecordPreservesExactInt64APIKeyCount proves an AppSync
// api_key_count above 2^53 renders exactly through the allowlist scalar
// string coercion (the int64 arm) instead of float64 rounding.
func TestCloudInventoryRecordPreservesExactInt64APIKeyCount(t *testing.T) {
	t.Parallel()

	arn := "arn:aws:appsync:us-east-1:000000000000:apis/api-orders"
	payload := []byte(`{
		"arn":"` + arn + `",
		"resource_type":"aws_appsync_graphql_api",
		"account_id":"000000000000",
		"resource_id":"api-orders",
		"region":"us-east-1",
		"attributes":{"api_key_count":9007199254740993}
	}`)
	record, ok := cloudInventoryRecordFromRow(cloud.AWSResourceFactKind, arn, payload)
	if !ok {
		t.Fatal("cloudInventoryRecordFromRow() ok = false, want true")
	}
	if got, want := record.Attributes["api_key_count"], "9007199254740993"; got != want {
		t.Fatalf("api_key_count = %#v, want %q", got, want)
	}
}
