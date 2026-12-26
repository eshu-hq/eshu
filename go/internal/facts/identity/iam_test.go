// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package identity

import (
	"strings"
	"testing"
)

func TestSecretsIAMFactKindsAndSchemaVersions(t *testing.T) {
	want := []string{
		AWSIAMPrincipalFactKind,
		AWSIAMTrustPolicyFactKind,
		AWSIAMPermissionPolicyFactKind,
		AWSIAMPolicyAttachmentFactKind,
		AWSIAMPermissionBoundaryFactKind,
		AWSIAMInstanceProfileFactKind,
		AWSIAMAccessAnalyzerFindingFactKind,
		GCPIAMPrincipalFactKind,
		GCPIAMTrustPolicyFactKind,
		GCPIAMPermissionPolicyFactKind,
		KubernetesServiceAccountFactKind,
		KubernetesRBACRoleFactKind,
		KubernetesRBACBindingFactKind,
		KubernetesWorkloadIdentityUseFactKind,
		KubernetesGCPWorkloadIdentityBindingFactKind,
		KubernetesServiceAccountTokenPostureFactKind,
		EKSIRSAAnnotationFactKind,
		EKSPodIdentityAssociationFactKind,
		VaultAuthMountFactKind,
		VaultAuthRoleFactKind,
		VaultACLPolicyFactKind,
		VaultIdentityEntityFactKind,
		VaultIdentityAliasFactKind,
		VaultIdentityGroupFactKind,
		VaultKVMetadataFactKind,
		VaultSecretEngineMountFactKind,
		SecretsIAMCoverageWarningFactKind,
	}

	got := SecretsIAMFactKinds()
	if len(got) != len(want) {
		t.Fatalf("SecretsIAMFactKinds len = %d, want %d: %#v", len(got), len(want), got)
	}
	for index, kind := range want {
		if got[index] != kind {
			t.Fatalf("SecretsIAMFactKinds[%d] = %q, want %q", index, got[index], kind)
		}
		version, ok := SecretsIAMSchemaVersion(kind)
		if !ok || version != SecretsIAMSchemaVersionV1 {
			t.Fatalf("SecretsIAMSchemaVersion(%q) = %q, %v; want %q, true", kind, version, ok, SecretsIAMSchemaVersionV1)
		}
	}
	if version, ok := SecretsIAMSchemaVersion("secrets_iam.unknown"); ok || version != "" {
		t.Fatalf("SecretsIAMSchemaVersion(unknown) = %q, %v; want empty false", version, ok)
	}

	got[0] = "mutated"
	if SecretsIAMFactKinds()[0] != AWSIAMPrincipalFactKind {
		t.Fatal("SecretsIAMFactKinds returned mutable backing slice")
	}
}

// TestSecretsIAMUnconsumedKindsCiteRetiredDisclosureLedger pins the #13258
// evidence rewrite for the four unconsumed IAM/RBAC kinds: each cites the
// no-consumer search instead of the retired internal/mcp kind-disclosure
// ledger.
func TestSecretsIAMUnconsumedKindsCiteRetiredDisclosureLedger(t *testing.T) {
	t.Parallel()

	const wantEvidence = "no-consumer search over reducer, projector, query, and storage trees; kind-disclosure ledger retired with internal/mcp (#13258)"
	want := map[string]bool{
		AWSIAMAccessAnalyzerFindingFactKind: true,
		AWSIAMInstanceProfileFactKind:       true,
		KubernetesRBACBindingFactKind:       true,
		KubernetesRBACRoleFactKind:          true,
	}
	for _, kind := range SecretsIAMFamilyDeclaration.Kinds {
		if !want[kind.Kind] {
			continue
		}
		delete(want, kind.Kind)
		if kind.Disposition != "unconsumed" {
			t.Errorf("%s Disposition = %q, want unconsumed", kind.Kind, kind.Disposition)
		}
		if kind.NoReducerEvidence != wantEvidence {
			t.Errorf("%s NoReducerEvidence = %q, want %q", kind.Kind, kind.NoReducerEvidence, wantEvidence)
		}
	}
	for missing := range want {
		t.Errorf("SecretsIAMFamilyDeclaration missing %q", missing)
	}
}

func TestSecretsIAMFamilyPayloadSchemasUseCanonicalPrefix(t *testing.T) {
	t.Parallel()
	const wantPrefix = "github.com/eshu-hq/eshu-sdk/factschema/schema/"
	for _, k := range SecretsIAMFamilyDeclaration.Kinds {
		if !strings.HasPrefix(k.PayloadSchema, wantPrefix) {
			t.Errorf("%s PayloadSchema = %q, want prefix %q", k.Kind, k.PayloadSchema, wantPrefix)
		}
	}
}
