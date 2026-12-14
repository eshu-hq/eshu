// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secretsiam

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
)

const (
	vaultK8sTestSA     = "sha256:sa-vault-only"
	vaultK8sTestRole   = "sha256:vault-role-k8s"
	vaultK8sTestPolicy = "sha256:vault-policy-k8s"
	vaultK8sTestMount  = "sha256:vault-mount-k8s"
	vaultK8sTestKV     = "sha256:kv-path-k8s"
)

// vaultK8sOnlyEnvelopes is a Kubernetes ServiceAccount that authenticates to a
// Vault Kubernetes auth role with no AWS or GCP identity hop.
func vaultK8sOnlyEnvelopes(workloadIDs ...string) []facts.Envelope {
	envelopes := []facts.Envelope{
		secretsIAMReducerFact("sa", factsidentity.KubernetesServiceAccountFactKind, "k8s-scope", "k8s-gen", map[string]any{
			"provider":                 "kubernetes",
			"service_account_join_key": vaultK8sTestSA,
		}),
	}
	for _, id := range workloadIDs {
		envelopes = append(envelopes, secretsIAMReducerFact("workload-"+id, factsidentity.KubernetesWorkloadIdentityUseFactKind, "k8s-scope", "k8s-gen", map[string]any{
			"provider":                 "kubernetes",
			"service_account_join_key": vaultK8sTestSA,
			"workload_object_id":       id,
			"workload_kind":            "deployments",
		}))
	}
	return append(envelopes,
		secretsIAMReducerFact("vault-role", factsidentity.VaultAuthRoleFactKind, "vault-scope", "vault-gen", map[string]any{
			"provider":                        "vault",
			"auth_method":                     "kubernetes",
			"role_join_key":                   vaultK8sTestRole,
			"mount_join_key":                  vaultK8sTestMount,
			"bound_service_account_join_keys": []string{vaultK8sTestSA},
			"token_policy_join_keys":          []string{vaultK8sTestPolicy},
		}),
		secretsIAMReducerFact("vault-policy", factsidentity.VaultACLPolicyFactKind, "vault-scope", "vault-gen", map[string]any{
			"provider":        "vault",
			"policy_join_key": vaultK8sTestPolicy,
			"rules": []map[string]any{{
				"path_fingerprint": vaultK8sTestKV,
				"capabilities":     []string{"read"},
			}},
		}),
		secretsIAMReducerFact("vault-kv", factsidentity.VaultKVMetadataFactKind, "vault-scope", "vault-gen", map[string]any{
			"provider":            "vault",
			"mount_join_key":      vaultK8sTestMount,
			"kv_path_fingerprint": vaultK8sTestKV,
		}),
	)
}

func TestVaultOnlyServiceAccountEmitsVaultKubernetesChain(t *testing.T) {
	t.Parallel()

	models, _, err := BuildSecretsIAMTrustChainReadModels(vaultK8sOnlyEnvelopes("workload-a"))
	if err != nil {
		t.Fatalf("BuildSecretsIAMTrustChainReadModels() error = %v", err)
	}
	if got, want := len(models.IdentityTrustChains), 1; got != want {
		t.Fatalf("IdentityTrustChains len = %d, want %d: %#v", got, want, models.IdentityTrustChains)
	}
	chain := models.IdentityTrustChains[0]
	wantID := secretsIAMID("vault_k8s_identity_trust_chain", vaultK8sTestSA, "workload-a", vaultK8sTestRole)
	if chain.ChainID != wantID {
		t.Fatalf("ChainID = %q, want %q", chain.ChainID, wantID)
	}
	if chain.State != SecretsIAMTrustChainStateExact || chain.Confidence != "exact" {
		t.Fatalf("State/Confidence = %q/%q, want exact/exact", chain.State, chain.Confidence)
	}
	if chain.IAMRoleFingerprint != "" || chain.IAMRoleCloudResourceUID != "" || chain.IAMRoleAssumeMode != "" {
		t.Fatalf("IAM fields = %#v, want empty for a Vault-only chain", chain)
	}
	if chain.VaultRoleJoinKey != vaultK8sTestRole || chain.VaultMountJoinKey != vaultK8sTestMount {
		t.Fatalf("Vault keys = %q/%q", chain.VaultRoleJoinKey, chain.VaultMountJoinKey)
	}
	if got, want := chain.EvidenceFactIDs, []string{"vault-role", "workload-workload-a"}; !slices.Equal(got, want) {
		t.Fatalf("EvidenceFactIDs = %v, want %v", got, want)
	}
	if _, ok := postureGapTypes(models)["missing_identity_provider_hop"]; ok {
		t.Fatalf("unexpected missing_identity_provider_hop for a Vault Kubernetes chain: %#v", models.PostureGaps)
	}
	if got, want := len(models.SecretAccessPaths), 1; got != want {
		t.Fatalf("SecretAccessPaths len = %d, want %d: %#v", got, want, models.SecretAccessPaths)
	}
	path := models.SecretAccessPaths[0]
	if path.ChainID != wantID {
		t.Fatalf("path.ChainID = %q, want %q", path.ChainID, wantID)
	}
	if got, want := path.PathID, secretsIAMID("secret_access_path", wantID, vaultK8sTestPolicy, vaultK8sTestKV); got != want {
		t.Fatalf("PathID = %q, want %q", got, want)
	}
}

func TestVaultOnlyServiceAccountEmitsOneChainPerWorkload(t *testing.T) {
	t.Parallel()

	models, _, err := BuildSecretsIAMTrustChainReadModels(vaultK8sOnlyEnvelopes("workload-a", "workload-b"))
	if err != nil {
		t.Fatalf("BuildSecretsIAMTrustChainReadModels() error = %v", err)
	}
	if got, want := len(models.IdentityTrustChains), 2; got != want {
		t.Fatalf("IdentityTrustChains len = %d, want %d", got, want)
	}
	seen := map[string]bool{}
	for _, chain := range models.IdentityTrustChains {
		seen[chain.ChainID] = true
	}
	for _, id := range []string{"workload-a", "workload-b"} {
		if !seen[secretsIAMID("vault_k8s_identity_trust_chain", vaultK8sTestSA, id, vaultK8sTestRole)] {
			t.Fatalf("missing Vault Kubernetes chain for %s: %#v", id, models.IdentityTrustChains)
		}
	}
}

// awsVaultEnvelopes adds an IRSA hop on top of the Vault-only fixture. When
// exactTrust is false the IAM trust policy carries no matching subject, so the
// AWS chain cannot be exact.
func awsVaultEnvelopes(exactTrust bool) []facts.Envelope {
	roleARN := "arn:aws:iam::123456789012:role/vault-client"
	subject := "sha256:web-identity-subject"
	trustSubjects := []string{subject}
	if !exactTrust {
		trustSubjects = []string{"sha256:other-subject"}
	}
	return append(vaultK8sOnlyEnvelopes("workload-a"),
		secretsIAMReducerFact("irsa", factsidentity.EKSIRSAAnnotationFactKind, "k8s-scope", "k8s-gen", map[string]any{
			"provider":                         "kubernetes",
			"service_account_join_key":         vaultK8sTestSA,
			"role_arn":                         roleARN,
			"web_identity_subject_fingerprint": subject,
		}),
		secretsIAMReducerFact("principal", factsidentity.AWSIAMPrincipalFactKind, "aws-scope", "aws-gen", map[string]any{
			"provider":       "aws_iam",
			"principal_arn":  roleARN,
			"principal_type": "aws_iam_role",
			"account_id":     "123456789012",
			"region":         "us-east-1",
		}),
		secretsIAMReducerFact("trust", factsidentity.AWSIAMTrustPolicyFactKind, "aws-scope", "aws-gen", map[string]any{
			"provider":                          "aws_iam",
			"role_arn":                          roleARN,
			"effect":                            "Allow",
			"actions":                           []string{"sts:assumerolewithwebidentity"},
			"web_identity_subject_fingerprints": trustSubjects,
		}),
	)
}

func TestExactAWSChainCoversVaultPairSoNoVaultKubernetesChain(t *testing.T) {
	t.Parallel()

	models, _, err := BuildSecretsIAMTrustChainReadModels(awsVaultEnvelopes(true))
	if err != nil {
		t.Fatalf("BuildSecretsIAMTrustChainReadModels() error = %v", err)
	}
	if got, want := len(models.IdentityTrustChains), 1; got != want {
		t.Fatalf("IdentityTrustChains len = %d, want %d: %#v", got, want, models.IdentityTrustChains)
	}
	chain := models.IdentityTrustChains[0]
	roleFingerprint := secretsIAMFingerprint("iam_role", "arn:aws:iam::123456789012:role/vault-client")
	wantID := secretsIAMID("identity_trust_chain", vaultK8sTestSA, "workload-a", roleFingerprint, vaultK8sTestRole)
	if chain.ChainID != wantID {
		t.Fatalf("AWS ChainID = %q, want byte-identical %q", chain.ChainID, wantID)
	}
	if chain.IAMRoleFingerprint == "" {
		t.Fatal("AWS chain lost its IAM role fingerprint")
	}
}

func TestInexactAWSTrustStillEmitsVaultKubernetesChain(t *testing.T) {
	t.Parallel()

	models, _, err := BuildSecretsIAMTrustChainReadModels(awsVaultEnvelopes(false))
	if err != nil {
		t.Fatalf("BuildSecretsIAMTrustChainReadModels() error = %v", err)
	}
	if got, want := len(models.IdentityTrustChains), 1; got != want {
		t.Fatalf("IdentityTrustChains len = %d, want %d: %#v", got, want, models.IdentityTrustChains)
	}
	wantID := secretsIAMID("vault_k8s_identity_trust_chain", vaultK8sTestSA, "workload-a", vaultK8sTestRole)
	if got := models.IdentityTrustChains[0].ChainID; got != wantID {
		t.Fatalf("ChainID = %q, want Vault Kubernetes chain %q", got, wantID)
	}
	if _, ok := postureGapTypes(models)["missing_exact_iam_trust"]; !ok {
		t.Fatalf("missing_exact_iam_trust gap dropped: %#v", models.PostureGaps)
	}
}

func TestServiceAccountWithoutAnyHopKeepsMissingIdentityProviderGap(t *testing.T) {
	t.Parallel()

	envelopes := vaultK8sOnlyEnvelopes("workload-a")[:2] // SA + workload only
	models, _, err := BuildSecretsIAMTrustChainReadModels(envelopes)
	if err != nil {
		t.Fatalf("BuildSecretsIAMTrustChainReadModels() error = %v", err)
	}
	if got := len(models.IdentityTrustChains); got != 0 {
		t.Fatalf("IdentityTrustChains len = %d, want 0", got)
	}
	if _, ok := postureGapTypes(models)["missing_identity_provider_hop"]; !ok {
		t.Fatalf("missing_identity_provider_hop gap not emitted: %#v", models.PostureGaps)
	}
}

func postureGapTypes(models SecretsIAMTrustChainReadModels) map[string]SecretsIAMPostureGap {
	out := map[string]SecretsIAMPostureGap{}
	for _, gap := range models.PostureGaps {
		out[gap.GapType] = gap
	}
	return out
}
