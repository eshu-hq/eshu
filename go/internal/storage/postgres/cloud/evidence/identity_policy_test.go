// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/cloudinventory"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

// TestPostgresCloudIdentityPolicyEvidenceLoaderMapsAzureIdentityFacts proves
// the loader reads only bounded Azure identity-policy fields and keyed
// fingerprints for one scope generation. Raw principal GUIDs and assignment
// scopes must not leave the source-fact payload.
func TestPostgresCloudIdentityPolicyEvidenceLoaderMapsAzureIdentityFacts(t *testing.T) {
	t.Parallel()

	const (
		scopeID      = "azure:tenant:subscription:sub-1:all:all:resource_graph"
		generationID = "gen-identity-1"
		armID        = "/subscriptions/sub-1/resourceGroups/rg/providers/Microsoft.Compute/virtualMachines/vm"
	)
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{
				{
					cloud.AzureIdentityObservationFactKind,
					armID,
					"identity-stable-1",
					[]byte(`{
						"arm_resource_id":"` + armID + `",
						"identity_type":"system_assigned",
						"role_class":"contributor",
						"assignment_scope":"/subscriptions/sub-1/providers/Microsoft.Authorization/roleAssignments/raw-scope-marker",
						"principal_fingerprint":"principal-marker",
						"tenant_fingerprint":"tenant-marker"
					}`),
				},
				{
					cloud.AzureIdentityObservationFactKind,
					"not-an-arm-id",
					"identity-stable-ambiguous",
					[]byte(`{
						"arm_resource_id":"not-an-arm-id",
						"identity_type":"system_assigned",
						"principal_fingerprint":"bad-marker"
					}`),
				},
			}},
		},
	}

	loader := PostgresCloudIdentityPolicyEvidenceLoader{DB: db}
	records, err := loader.LoadCloudIdentityPolicyEvidence(context.Background(), scopeID, generationID)
	if err != nil {
		t.Fatalf("LoadCloudIdentityPolicyEvidence() error = %v, want nil", err)
	}
	if got, want := len(records), 1; got != want {
		t.Fatalf("len(records) = %d, want %d (ambiguous ARM identity dropped)", got, want)
	}
	record := records[0]
	if record.Provider != cloudinventory.ProviderAzure {
		t.Fatalf("provider = %q, want %q", record.Provider, cloudinventory.ProviderAzure)
	}
	if record.RawIdentity != armID {
		t.Fatalf("raw identity = %q, want %q", record.RawIdentity, armID)
	}
	if record.IdentityType != "system_assigned" || record.RoleClass != "contributor" {
		t.Fatalf("bounded fields = (%q,%q), want system_assigned/contributor", record.IdentityType, record.RoleClass)
	}
	if record.PrincipalFingerprint != "principal-marker" || record.TenantFingerprint != "tenant-marker" {
		t.Fatalf("fingerprints = %#v", record)
	}
	if strings.Contains(fmt.Sprintf("%#v", record), "raw-scope-marker") {
		t.Fatalf("raw assignment scope leaked into loader record: %#v", record)
	}
}

// TestCloudIdentityPolicyEvidenceQueryIsBounded proves the SQL allowlist stays
// scoped to azure_identity_observation rows from one non-tombstoned generation.
func TestCloudIdentityPolicyEvidenceQueryIsBounded(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"azure_identity_observation",
		"fact.scope_id = $1",
		"fact.generation_id = $2",
		"fact.is_tombstone = FALSE",
		"arm_resource_id",
	} {
		if !strings.Contains(listCloudIdentityPolicyEvidenceForGenerationQuery, want) {
			t.Fatalf("listCloudIdentityPolicyEvidenceForGenerationQuery missing %q", want)
		}
	}
}

// TestPostgresCloudIdentityPolicyEvidenceLoaderRequiresScopeAndGeneration
// proves blank selectors are rejected instead of widening the fact scan.
func TestPostgresCloudIdentityPolicyEvidenceLoaderRequiresScopeAndGeneration(t *testing.T) {
	t.Parallel()

	loader := PostgresCloudIdentityPolicyEvidenceLoader{DB: &fakeExecQueryer{}}
	if _, err := loader.LoadCloudIdentityPolicyEvidence(context.Background(), "", "gen-1"); err == nil {
		t.Fatal("blank scope: error = nil, want non-nil")
	}
	if _, err := loader.LoadCloudIdentityPolicyEvidence(context.Background(), "scope-1", ""); err == nil {
		t.Fatal("blank generation: error = nil, want non-nil")
	}
}

// TestBoundedIdentityPolicyStringCapsCopiedFields proves source payload text
// cannot make reducer read-model rows grow without a fixed field bound.
func TestBoundedIdentityPolicyStringCapsCopiedFields(t *testing.T) {
	t.Parallel()

	got := boundedIdentityPolicyString(strings.Repeat("a", maxCloudIdentityPolicyEvidenceFieldLength+1))
	if len(got) != maxCloudIdentityPolicyEvidenceFieldLength {
		t.Fatalf("boundedIdentityPolicyString length = %d, want %d", len(got), maxCloudIdentityPolicyEvidenceFieldLength)
	}
}

// TestCloudIdentityPolicyEvidenceRecordFromRowRejectsUnusableRows pins every
// fail-closed guard in cloudIdentityPolicyEvidenceRecordFromRow: a wrong-kind
// row, a non-admitted identity, an undecodable payload, a missing identity
// type, and a fingerprint-less record must all report ok=false so the loader
// never admits evidence it cannot attach.
func TestCloudIdentityPolicyEvidenceRecordFromRowRejectsUnusableRows(t *testing.T) {
	t.Parallel()

	const armID = "/subscriptions/sub-1/resourceGroups/rg/providers/Microsoft.Compute/virtualMachines/vm"
	validPayload := []byte(`{
		"arm_resource_id":"` + armID + `",
		"identity_type":"system_assigned",
		"role_class":"contributor",
		"principal_fingerprint":"principal-marker",
		"tenant_fingerprint":"tenant-marker"
	}`)
	typedPayload := func(body string) []byte { return []byte(body) }

	for _, tc := range []struct {
		name     string
		factKind string
		identity string
		payload  []byte
		wantOK   bool
	}{
		{"wrong kind", "azure_resource_change", armID, validPayload, false},
		{"non-admitted identity", cloud.AzureIdentityObservationFactKind, "not-an-arm-id", validPayload, false},
		{"undecodable payload", cloud.AzureIdentityObservationFactKind, armID, typedPayload("{bad json"), false},
		{"missing identity type", cloud.AzureIdentityObservationFactKind, armID, typedPayload(`{"role_class":"contributor","principal_fingerprint":"p"}`), false},
		{"no fingerprint", cloud.AzureIdentityObservationFactKind, armID, typedPayload(`{"identity_type":"system_assigned"}`), false},
		{"valid", cloud.AzureIdentityObservationFactKind, armID, validPayload, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, ok := cloudIdentityPolicyEvidenceRecordFromRow(tc.factKind, tc.identity, "stable-key-1", tc.payload); ok != tc.wantOK {
				t.Fatalf("cloudIdentityPolicyEvidenceRecordFromRow() ok = %v, want %v", ok, tc.wantOK)
			}
		})
	}
}
