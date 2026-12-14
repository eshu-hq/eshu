// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secretsiam

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
)

// vaultTestRule is one plaintext ACL rule for the policy-match fixtures.
type vaultTestRule struct {
	path         string
	fingerprint  string
	capabilities []string
}

// vaultMatchEnvelopes builds a Vault-only chain whose role carries one token
// policy per entry in policies. Every policy and the KV entry live on cluster
// "vc-1" in the root namespace unless kvCluster overrides the KV side.
func vaultMatchEnvelopes(kvMount, kvPath, kvCluster string, policies ...[]vaultTestRule) []facts.Envelope {
	policyKeys := make([]string, 0, len(policies))
	for i := range policies {
		policyKeys = append(policyKeys, "sha256:policy-"+string(rune('a'+i)))
	}
	envelopes := []facts.Envelope{
		secretsIAMReducerFact("sa", factsidentity.KubernetesServiceAccountFactKind, "k8s-scope", "k8s-gen", map[string]any{
			"provider":                 "kubernetes",
			"service_account_join_key": vaultK8sTestSA,
		}),
		secretsIAMReducerFact("workload", factsidentity.KubernetesWorkloadIdentityUseFactKind, "k8s-scope", "k8s-gen", map[string]any{
			"provider":                 "kubernetes",
			"service_account_join_key": vaultK8sTestSA,
			"workload_object_id":       "workload-a",
		}),
		secretsIAMReducerFact("vault-role", factsidentity.VaultAuthRoleFactKind, "vault-scope", "vault-gen", map[string]any{
			"provider":                        "vault",
			"auth_method":                     "kubernetes",
			"role_join_key":                   vaultK8sTestRole,
			"mount_join_key":                  "sha256:auth-mount",
			"bound_service_account_join_keys": []string{vaultK8sTestSA},
			"token_policy_join_keys":          policyKeys,
		}),
	}
	for i, rules := range policies {
		ruleRows := make([]map[string]any, 0, len(rules))
		for _, rule := range rules {
			row := map[string]any{"capabilities": rule.capabilities}
			if rule.path != "" {
				row["path"] = rule.path
			}
			fingerprint := rule.fingerprint
			if fingerprint == "" {
				fingerprint = "sha256:rule-" + rule.path
			}
			row["path_fingerprint"] = fingerprint
			ruleRows = append(ruleRows, row)
		}
		envelopes = append(envelopes, secretsIAMReducerFact("vault-policy-"+policyKeys[i], factsidentity.VaultACLPolicyFactKind, "vault-scope", "vault-gen", map[string]any{
			"provider":         "vault",
			"policy_join_key":  policyKeys[i],
			"vault_cluster_id": "vc-1",
			"rules":            ruleRows,
		}))
	}
	kv := map[string]any{
		"provider":            "vault",
		"mount_join_key":      vaultK8sTestMount,
		"kv_path_fingerprint": vaultK8sTestKV,
		"vault_cluster_id":    kvCluster,
	}
	if kvMount != "" {
		kv["mount_path"] = kvMount
	}
	if kvPath != "" {
		kv["kv_path"] = kvPath
	}
	return append(envelopes, secretsIAMReducerFact("vault-kv", factsidentity.VaultKVMetadataFactKind, "vault-scope", "vault-gen", kv))
}

func buildVaultMatch(t *testing.T, envelopes []facts.Envelope) SecretsIAMTrustChainReadModels {
	t.Helper()
	models, _, err := BuildSecretsIAMTrustChainReadModels(envelopes)
	if err != nil {
		t.Fatalf("BuildSecretsIAMTrustChainReadModels() error = %v", err)
	}
	if got := len(models.IdentityTrustChains); got != 1 {
		t.Fatalf("IdentityTrustChains len = %d, want 1", got)
	}
	return models
}

func TestVaultPolicyPlaintextGlobGrantsDataRead(t *testing.T) {
	t.Parallel()

	models := buildVaultMatch(t, vaultMatchEnvelopes("secret/", "app/api", "vc-1",
		[]vaultTestRule{{path: "secret/data/app/*", capabilities: []string{"read"}}}))
	if got := len(models.SecretAccessPaths); got != 1 {
		t.Fatalf("SecretAccessPaths len = %d, want 1: %#v", got, models.SecretAccessPaths)
	}
	path := models.SecretAccessPaths[0]
	if path.MatchBasis != secretsIAMVaultMatchPlaintextGlob || path.AccessSegment != secretsIAMVaultAccessData {
		t.Fatalf("MatchBasis/AccessSegment = %q/%q, want plaintext_glob/data", path.MatchBasis, path.AccessSegment)
	}
	chainID := models.IdentityTrustChains[0].ChainID
	if want := secretsIAMID("secret_access_path", chainID, "sha256:policy-a", vaultK8sTestKV); path.PathID != want {
		t.Fatalf("PathID = %q, want %q (keyed by the KV fingerprint)", path.PathID, want)
	}
	if path.KVPathFingerprint != vaultK8sTestKV {
		t.Fatalf("KVPathFingerprint = %q, want the KV metadata fingerprint", path.KVPathFingerprint)
	}
}

func TestVaultPolicyGlobMatching(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		rulePath string
		kvMount  string
		kvPath   string
		want     bool
	}{
		{name: "exact path", rulePath: "secret/data/app/api", kvMount: "secret/", kvPath: "app/api", want: true},
		{name: "plus matches one segment", rulePath: "secret/data/+/api", kvMount: "secret", kvPath: "team/api", want: true},
		{name: "plus does not span two segments", rulePath: "secret/data/+/api", kvMount: "secret", kvPath: "team/x/api", want: false},
		{name: "trailing star mid segment", rulePath: "secret/data/ap*", kvMount: "secret/", kvPath: "app/api", want: true},
		{name: "trailing star needs a remainder", rulePath: "secret/data/app/*", kvMount: "secret/", kvPath: "app", want: false},
		{name: "multi segment mount", rulePath: "team/kv/data/db", kvMount: "team/kv/", kvPath: "db", want: true},
		{name: "rule without data segment", rulePath: "secret/app/*", kvMount: "secret/", kvPath: "app/api", want: false},
		{name: "other mount", rulePath: "other/data/app/api", kvMount: "secret/", kvPath: "app/api", want: false},
		{name: "longer kv path than exact rule", rulePath: "secret/data/app", kvMount: "secret/", kvPath: "app/api", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			models := buildVaultMatch(t, vaultMatchEnvelopes(tc.kvMount, tc.kvPath, "vc-1",
				[]vaultTestRule{{path: tc.rulePath, capabilities: []string{"read"}}}))
			if got := len(models.SecretAccessPaths) == 1; got != tc.want {
				t.Fatalf("granted = %v, want %v: %#v", got, tc.want, models.SecretAccessPaths)
			}
		})
	}
}

func TestVaultPolicyMetadataSegmentRecordsPathWithoutDataAccess(t *testing.T) {
	t.Parallel()

	models := buildVaultMatch(t, vaultMatchEnvelopes("secret/", "app/api", "vc-1",
		[]vaultTestRule{{path: "secret/metadata/app/*", capabilities: []string{"read", "list"}}}))
	if got := len(models.SecretAccessPaths); got != 1 {
		t.Fatalf("SecretAccessPaths len = %d, want 1", got)
	}
	if got := models.SecretAccessPaths[0].AccessSegment; got != secretsIAMVaultAccessMetadata {
		t.Fatalf("AccessSegment = %q, want metadata", got)
	}
}

func TestVaultPolicyExactDenyBeatsGlobReadInOnePolicy(t *testing.T) {
	t.Parallel()

	models := buildVaultMatch(t, vaultMatchEnvelopes("secret/", "app/api", "vc-1", []vaultTestRule{
		{path: "secret/data/app/*", capabilities: []string{"read"}},
		{path: "secret/data/app/api", capabilities: []string{"deny"}},
	}))
	if got := len(models.SecretAccessPaths); got != 0 {
		t.Fatalf("SecretAccessPaths len = %d, want 0 under an exact deny", got)
	}
	if _, ok := postureGapTypes(models)["vault_policy_denied"]; !ok {
		t.Fatalf("vault_policy_denied gap missing: %#v", models.PostureGaps)
	}
}

func TestVaultPolicyExactReadBeatsGlobDenyInOnePolicy(t *testing.T) {
	t.Parallel()

	models := buildVaultMatch(t, vaultMatchEnvelopes("secret/", "app/api", "vc-1", []vaultTestRule{
		{path: "secret/data/app/*", capabilities: []string{"deny"}},
		{path: "secret/data/app/api", capabilities: []string{"read"}},
	}))
	if got := len(models.SecretAccessPaths); got != 1 {
		t.Fatalf("SecretAccessPaths len = %d, want 1: the exact read rule wins", got)
	}
}

func TestVaultPolicyHigherPriorityDenyInAnotherPolicyBlocksRead(t *testing.T) {
	t.Parallel()

	models := buildVaultMatch(t, vaultMatchEnvelopes("secret/", "app/api", "vc-1",
		[]vaultTestRule{{path: "secret/data/app/*", capabilities: []string{"read"}}},
		[]vaultTestRule{{path: "secret/data/app/api", capabilities: []string{"deny"}}},
	))
	if got := len(models.SecretAccessPaths); got != 0 {
		t.Fatalf("SecretAccessPaths len = %d, want 0 when another policy's more specific rule denies", got)
	}
	if _, ok := postureGapTypes(models)["vault_policy_denied"]; !ok {
		t.Fatalf("vault_policy_denied gap missing: %#v", models.PostureGaps)
	}
}

func TestVaultPolicyPrecedenceOrder(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		winner string
		loser  string
	}{
		{name: "later first wildcard wins", winner: "secret/data/app/+/x", loser: "secret/data/+/api/x"},
		{name: "non trailing star beats trailing star", winner: "secret/data/app/+", loser: "secret/data/app/*"},
		{name: "fewer plus segments wins", winner: "secret/data/+/api/c", loser: "secret/data/+/+/c"},
		{name: "longer rule wins", winner: "secret/data/+/api", loser: "secret/data/+/ap"},
		{name: "lexicographically larger wins", winner: "secret/data/+/b", loser: "secret/data/+/a"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if !vaultRuleOutranks(tc.winner, tc.loser) {
				t.Fatalf("vaultRuleOutranks(%q, %q) = false, want true", tc.winner, tc.loser)
			}
			if vaultRuleOutranks(tc.loser, tc.winner) {
				t.Fatalf("vaultRuleOutranks(%q, %q) = true, want false", tc.loser, tc.winner)
			}
		})
	}
}

func TestVaultPolicyClusterMismatchDoesNotMatch(t *testing.T) {
	t.Parallel()

	models := buildVaultMatch(t, vaultMatchEnvelopes("secret/", "app/api", "vc-2",
		[]vaultTestRule{{path: "secret/data/app/*", capabilities: []string{"read"}}}))
	if got := len(models.SecretAccessPaths); got != 0 {
		t.Fatalf("SecretAccessPaths len = %d, want 0 across Vault clusters", got)
	}
}

func TestVaultPolicyNoFingerprintFallbackWhenPlaintextDisagrees(t *testing.T) {
	t.Parallel()

	// The rule fingerprint equals the KV fingerprint, but both sides carry
	// plaintext paths that do not match: plaintext decides.
	models := buildVaultMatch(t, vaultMatchEnvelopes("secret/", "app/api", "vc-1",
		[]vaultTestRule{{path: "secret/data/other", fingerprint: vaultK8sTestKV, capabilities: []string{"read"}}}))
	if got := len(models.SecretAccessPaths); got != 0 {
		t.Fatalf("SecretAccessPaths len = %d, want 0 without a plaintext match", got)
	}
}

func TestVaultPolicyFingerprintFallbackWhenKVPlaintextMissing(t *testing.T) {
	t.Parallel()

	models := buildVaultMatch(t, vaultMatchEnvelopes("", "", "vc-1",
		[]vaultTestRule{{path: "secret/data/app/api", fingerprint: vaultK8sTestKV, capabilities: []string{"read"}}}))
	if got := len(models.SecretAccessPaths); got != 1 {
		t.Fatalf("SecretAccessPaths len = %d, want 1 via fingerprint fallback", got)
	}
	if got := models.SecretAccessPaths[0].MatchBasis; got != secretsIAMVaultMatchFingerprintExact {
		t.Fatalf("MatchBasis = %q, want fingerprint_exact", got)
	}
}
