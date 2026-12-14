// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secretsiam

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// Vault compiles every policy a token carries into one ACL: the same rule
// path in several policies unions its capabilities, and across different
// paths only the highest-priority match applies
// (https://developer.hashicorp.com/vault/docs/concepts/policies, "Priority
// matching").

func TestVaultPolicyHigherPriorityReadInAnotherPolicyBeatsGlobDeny(t *testing.T) {
	t.Parallel()

	models := buildVaultMatch(t, vaultMatchEnvelopes("secret/", "app/api", "vc-1",
		[]vaultTestRule{{path: "secret/data/app/api", capabilities: []string{"read"}}},
		[]vaultTestRule{{path: "secret/data/app/*", capabilities: []string{"deny"}}},
	))
	if got := len(models.SecretAccessPaths); got != 1 {
		t.Fatalf("SecretAccessPaths len = %d, want 1: the exact read outranks the other policy's glob deny: %#v", got, models.PostureGaps)
	}
	if got := models.SecretAccessPaths[0].VaultPolicyJoinKey; got != "sha256:policy-a" {
		t.Fatalf("VaultPolicyJoinKey = %q, want the policy that holds the winning read", got)
	}
	if _, ok := postureGapTypes(models)["vault_policy_denied"]; ok {
		t.Fatalf("vault_policy_denied gap present although the deny rule does not apply")
	}
}

func TestVaultPolicyLowerPriorityDenyInAnotherPolicyDoesNotBlockRead(t *testing.T) {
	t.Parallel()

	models := buildVaultMatch(t, vaultMatchEnvelopes("secret/", "app/api", "vc-1",
		[]vaultTestRule{{path: "secret/data/app/*", capabilities: []string{"read"}}},
		[]vaultTestRule{{path: "secret/data/+/api", capabilities: []string{"deny"}}},
	))
	if got := len(models.SecretAccessPaths); got != 1 {
		t.Fatalf("SecretAccessPaths len = %d, want 1: secret/data/app/* outranks secret/data/+/api", got)
	}
}

func TestVaultPolicySamePathAcrossPoliciesUnionsDeny(t *testing.T) {
	t.Parallel()

	models := buildVaultMatch(t, vaultMatchEnvelopes("secret/", "app/api", "vc-1",
		[]vaultTestRule{{path: "secret/data/app/*", capabilities: []string{"read"}}},
		[]vaultTestRule{{path: "secret/data/app/*", capabilities: []string{"deny"}}},
	))
	if got := len(models.SecretAccessPaths); got != 0 {
		t.Fatalf("SecretAccessPaths len = %d, want 0: one path in two policies unions to deny", got)
	}
	if _, ok := postureGapTypes(models)["vault_policy_denied"]; !ok {
		t.Fatalf("vault_policy_denied gap missing: %#v", models.PostureGaps)
	}
}

func TestVaultPolicyMountGlobCoversDataAndMetadata(t *testing.T) {
	t.Parallel()

	models := buildVaultMatch(t, vaultMatchEnvelopes("secret/", "app/api", "vc-1",
		[]vaultTestRule{{path: "secret/*", capabilities: []string{"read"}}}))
	segments := map[string]string{}
	for _, path := range models.SecretAccessPaths {
		if prior, dup := segments[path.PathID]; dup {
			t.Fatalf("PathID %q repeats for segments %q and %q", path.PathID, prior, path.AccessSegment)
		}
		segments[path.PathID] = path.AccessSegment
	}
	got := map[string]bool{}
	for _, segment := range segments {
		got[segment] = true
	}
	if len(segments) != 2 || !got[secretsIAMVaultAccessData] || !got[secretsIAMVaultAccessMetadata] {
		t.Fatalf("access segments = %v, want one data and one metadata path: %#v", segments, models.SecretAccessPaths)
	}
	chainID := models.IdentityTrustChains[0].ChainID
	for id, segment := range segments {
		if segment == secretsIAMVaultAccessData && id != secretsIAMID("secret_access_path", chainID, "sha256:policy-a", vaultK8sTestKV) {
			t.Fatalf("data PathID = %q, want the unchanged data identity", id)
		}
	}
}

func TestVaultPolicyPlusOverMountSegmentMatches(t *testing.T) {
	t.Parallel()

	models := buildVaultMatch(t, vaultMatchEnvelopes("secret/", "app/api", "vc-1",
		[]vaultTestRule{{path: "+/data/app/api", capabilities: []string{"read"}}}))
	if got := len(models.SecretAccessPaths); got != 1 {
		t.Fatalf("SecretAccessPaths len = %d, want 1: + matches the mount segment", got)
	}
}

// withVaultNamespaces sets the namespace of every Vault ACL policy fact and
// of the KV metadata fact.
func withVaultNamespaces(envelopes []facts.Envelope, policyNamespace, kvNamespace string) []facts.Envelope {
	for i := range envelopes {
		switch envelopes[i].FactID {
		case "vault-kv":
			if kvNamespace != "" {
				envelopes[i].Payload["namespace"] = kvNamespace
			}
		default:
			if policyNamespace != "" && len(envelopes[i].FactID) > len("vault-policy-") && envelopes[i].FactID[:len("vault-policy-")] == "vault-policy-" {
				envelopes[i].Payload["namespace"] = policyNamespace
			}
		}
	}
	return envelopes
}

func TestVaultPolicyNamespaceResolution(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name            string
		rulePath        string
		policyNamespace string
		kvNamespace     string
		want            bool
	}{
		{name: "same namespace", rulePath: "secret/data/app/api", policyNamespace: "ns1", kvNamespace: "ns1", want: true},
		{name: "parent policy names the child path", rulePath: "ns2/secret/data/app/api", policyNamespace: "ns1", kvNamespace: "ns1/ns2", want: true},
		{name: "root policy names a nested path", rulePath: "ns1/ns2/secret/*", kvNamespace: "ns1/ns2", want: true},
		{name: "parent policy without the child prefix", rulePath: "secret/data/app/api", policyNamespace: "ns1", kvNamespace: "ns1/ns2", want: false},
		{name: "child policy cannot reach the parent", rulePath: "secret/data/app/api", policyNamespace: "ns1/ns2", kvNamespace: "ns1", want: false},
		{name: "sibling namespace", rulePath: "secret/data/app/api", policyNamespace: "ns1", kvNamespace: "ns3", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			envelopes := withVaultNamespaces(vaultMatchEnvelopes("secret/", "app/api", "vc-1",
				[]vaultTestRule{{path: tc.rulePath, capabilities: []string{"read"}}}), tc.policyNamespace, tc.kvNamespace)
			models := buildVaultMatch(t, envelopes)
			if got := len(models.SecretAccessPaths) > 0; got != tc.want {
				t.Fatalf("granted = %v, want %v: %#v", got, tc.want, models.SecretAccessPaths)
			}
		})
	}
}

func TestVaultPolicyMixedPlaintextAndFingerprintDenyFailClosed(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		kvMount string
		kvPath  string
		policyA []vaultTestRule
		policyB []vaultTestRule
	}{
		{
			name:    "plaintext exact read vs fingerprint-only exact deny",
			kvMount: "secret/",
			kvPath:  "app/api",
			policyA: []vaultTestRule{{path: "secret/data/app/api", capabilities: []string{"read"}}},
			policyB: []vaultTestRule{{fingerprint: vaultK8sTestKV, capabilities: []string{"deny"}}},
		},
		{
			name:    "fingerprint-only exact deny vs plaintext exact read (reverse order)",
			kvMount: "secret/",
			kvPath:  "app/api",
			policyA: []vaultTestRule{{fingerprint: vaultK8sTestKV, capabilities: []string{"deny"}}},
			policyB: []vaultTestRule{{path: "secret/data/app/api", capabilities: []string{"read"}}},
		},
		{
			name:    "plaintext glob read vs fingerprint-only exact deny",
			kvMount: "secret/",
			kvPath:  "app/api",
			policyA: []vaultTestRule{{path: "secret/data/app/*", capabilities: []string{"read"}}},
			policyB: []vaultTestRule{{fingerprint: vaultK8sTestKV, capabilities: []string{"deny"}}},
		},
		{
			name:    "plaintext exact deny vs fingerprint-only exact read",
			kvMount: "secret/",
			kvPath:  "app/api",
			policyA: []vaultTestRule{{path: "secret/data/app/api", capabilities: []string{"deny"}}},
			policyB: []vaultTestRule{{fingerprint: vaultK8sTestKV, capabilities: []string{"read"}}},
		},
		{
			name:    "non-plaintext kv with plaintext rule read vs fingerprint-only deny",
			kvMount: "",
			kvPath:  "",
			policyA: []vaultTestRule{{path: "secret/data/app/api", fingerprint: vaultK8sTestKV, capabilities: []string{"read"}}},
			policyB: []vaultTestRule{{fingerprint: vaultK8sTestKV, capabilities: []string{"deny"}}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			models := buildVaultMatch(t, vaultMatchEnvelopes(tc.kvMount, tc.kvPath, "vc-1", tc.policyA, tc.policyB))
			if got := len(models.SecretAccessPaths); got != 0 {
				t.Fatalf("SecretAccessPaths len = %d, want 0 (deny must beat read): %#v", got, models.SecretAccessPaths)
			}
			if _, ok := postureGapTypes(models)["vault_policy_denied"]; !ok {
				t.Fatalf("vault_policy_denied gap missing: %#v", models.PostureGaps)
			}
		})
	}
}
