// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package access

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
	payloadcore "github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
)

const (
	bridgeTestRole   = "sha256:vault-role-cloud"
	bridgeTestPolicy = "sha256:vault-policy-cloud"
	bridgeTestKV     = "sha256:kv-cloud"
	bridgeTestARN    = "arn:aws:iam::123456789012:role/ci-deployer"
)

func vaultCloudRoleFact(authMethod string, bound map[string]any) facts.Envelope {
	payload := map[string]any{
		"provider":               "vault",
		"auth_method":            authMethod,
		"role_join_key":          bridgeTestRole,
		"mount_join_key":         "sha256:auth-mount-cloud",
		"token_policy_join_keys": []string{bridgeTestPolicy},
	}
	for k, v := range bound {
		payload[k] = v
	}
	return secretsIAMReducerFact("vault-role-"+authMethod, factsidentity.VaultAuthRoleFactKind, "vault-scope", "vault-gen", payload)
}

func vaultCloudPolicyAndKV() []facts.Envelope {
	return []facts.Envelope{
		secretsIAMReducerFact("vault-policy", factsidentity.VaultACLPolicyFactKind, "vault-scope", "vault-gen", map[string]any{
			"provider":        "vault",
			"policy_join_key": bridgeTestPolicy,
			"rules":           []map[string]any{{"path_fingerprint": bridgeTestKV, "capabilities": []string{"read"}}},
		}),
		secretsIAMReducerFact("vault-kv", factsidentity.VaultKVMetadataFactKind, "vault-scope", "vault-gen", map[string]any{
			"provider":            "vault",
			"mount_join_key":      "sha256:kv-mount",
			"kv_path_fingerprint": bridgeTestKV,
		}),
	}
}

func awsPrincipalFact(id, arn, principalType, accountID string) facts.Envelope {
	return secretsIAMReducerFact(id, factsidentity.AWSIAMPrincipalFactKind, "aws-scope", "aws-gen", map[string]any{
		"provider":       "aws_iam",
		"principal_arn":  arn,
		"principal_type": principalType,
		"account_id":     accountID,
		"region":         "us-east-1",
	})
}

func TestVaultAWSAuthRoleBridgesToExactIAMRole(t *testing.T) {
	t.Parallel()

	envelopes := append(vaultCloudPolicyAndKV(),
		vaultCloudRoleFact("aws", map[string]any{"bound_aws_arns": []string{bridgeTestARN}}),
		awsPrincipalFact("principal", bridgeTestARN, "aws_iam_role", "123456789012"),
	)
	models, _, err := BuildSecretsIAMTrustChainReadModels(envelopes)
	if err != nil {
		t.Fatalf("BuildSecretsIAMTrustChainReadModels() error = %v", err)
	}
	if got := len(models.VaultCloudBridges); got != 1 {
		t.Fatalf("VaultCloudBridges len = %d, want 1: %#v", got, models.VaultCloudBridges)
	}
	bridge := models.VaultCloudBridges[0]
	wantUID := payloadcore.CloudResourceUID("123456789012", "us-east-1", "aws_iam_role", bridgeTestARN)
	if bridge.CloudResourceUID != wantUID {
		t.Fatalf("CloudResourceUID = %q, want %q", bridge.CloudResourceUID, wantUID)
	}
	if want := secretsIAMID("vault_cloud_bridge", bridgeTestRole, wantUID); bridge.BridgeID != want {
		t.Fatalf("BridgeID = %q, want %q", bridge.BridgeID, want)
	}
	if bridge.PrincipalKind != secretsIAMBridgePrincipalAWS || bridge.AuthMethod != "aws" || bridge.MatchBasis != secretsIAMBridgeMatchExactBoundPrincipal {
		t.Fatalf("bridge kind/method/basis = %q/%q/%q", bridge.PrincipalKind, bridge.AuthMethod, bridge.MatchBasis)
	}
	if bridge.State != SecretsIAMTrustChainStateExact {
		t.Fatalf("State = %q, want exact", bridge.State)
	}
	if got := len(models.SecretAccessPaths); got != 1 {
		t.Fatalf("SecretAccessPaths len = %d, want 1 (bridge reaches the policy without a K8s chain)", got)
	}
	if got := models.SecretAccessPaths[0].ChainID; got != bridge.BridgeID {
		t.Fatalf("path ChainID = %q, want the bridge id", got)
	}
}

func TestVaultAWSAuthRoleBridgesToIAMUser(t *testing.T) {
	t.Parallel()

	userARN := "arn:aws:iam::123456789012:user/deployer"
	envelopes := []facts.Envelope{
		vaultCloudRoleFact("aws", map[string]any{"bound_aws_arns": []string{userARN}}),
		awsPrincipalFact("principal", userARN, "aws_iam_user", "123456789012"),
	}
	models, _, err := BuildSecretsIAMTrustChainReadModels(envelopes)
	if err != nil {
		t.Fatalf("BuildSecretsIAMTrustChainReadModels() error = %v", err)
	}
	if got := len(models.VaultCloudBridges); got != 1 {
		t.Fatalf("VaultCloudBridges len = %d, want 1", got)
	}
	if want := payloadcore.CloudResourceUID("123456789012", "us-east-1", "aws_iam_user", userARN); models.VaultCloudBridges[0].CloudResourceUID != want {
		t.Fatalf("CloudResourceUID = %q, want IAM user uid %q", models.VaultCloudBridges[0].CloudResourceUID, want)
	}
}

func TestVaultAWSAuthRoleBridgeGaps(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		bound   []string
		extra   []facts.Envelope
		wantGap string
	}{
		{name: "wildcard bound principal", bound: []string{"arn:aws:iam::123456789012:role/*"}, wantGap: "wildcard_bound_principal"},
		{name: "no principal resource", bound: []string{bridgeTestARN}, wantGap: "missing_bound_principal_resource"},
		{
			name:  "ambiguous principal resource",
			bound: []string{bridgeTestARN},
			extra: []facts.Envelope{
				awsPrincipalFact("principal-a", bridgeTestARN, "aws_iam_role", "123456789012"),
				awsPrincipalFact("principal-b", bridgeTestARN, "aws_iam_role", "210987654321"),
			},
			wantGap: "ambiguous_bound_principal_resource",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			envelopes := append([]facts.Envelope{vaultCloudRoleFact("aws", map[string]any{"bound_aws_arns": tc.bound})}, tc.extra...)
			models, _, err := BuildSecretsIAMTrustChainReadModels(envelopes)
			if err != nil {
				t.Fatalf("BuildSecretsIAMTrustChainReadModels() error = %v", err)
			}
			if got := len(models.VaultCloudBridges); got != 0 {
				t.Fatalf("VaultCloudBridges len = %d, want 0", got)
			}
			if _, ok := postureGapTypes(models)[tc.wantGap]; !ok {
				t.Fatalf("gap %q missing: %#v", tc.wantGap, models.PostureGaps)
			}
		})
	}
}

func TestVaultKubernetesAuthRoleNeverBridgesToCloud(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		vaultCloudRoleFact("kubernetes", map[string]any{"bound_aws_arns": []string{bridgeTestARN}}),
		awsPrincipalFact("principal", bridgeTestARN, "aws_iam_role", "123456789012"),
	}
	models, _, err := BuildSecretsIAMTrustChainReadModels(envelopes)
	if err != nil {
		t.Fatalf("BuildSecretsIAMTrustChainReadModels() error = %v", err)
	}
	if got := len(models.VaultCloudBridges); got != 0 {
		t.Fatalf("VaultCloudBridges len = %d, want 0 for a kubernetes auth method", got)
	}
}

func gcpTrustFact(id, email, cloudUID string) facts.Envelope {
	return secretsIAMReducerFact(id, factsidentity.GCPIAMTrustPolicyFactKind, "gcp-scope", "gcp-gen", map[string]any{
		"provider":                                  "gcp_iam",
		"target_service_account_email_digest":       GCPServiceAccountEmailDigest(email),
		"target_service_account_cloud_resource_uid": cloudUID,
		"role": "roles/iam.workloadIdentityUser",
	})
}

func TestVaultGCPAuthRoleBridgesToServiceAccount(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		vaultCloudRoleFact("gcp", map[string]any{"bound_gcp_service_accounts": []string{"Deployer@Proj.iam.gserviceaccount.com"}}),
		gcpTrustFact("gcp-trust-a", "deployer@proj.iam.gserviceaccount.com", "gcp-sa-uid"),
		gcpTrustFact("gcp-trust-b", "deployer@proj.iam.gserviceaccount.com", "gcp-sa-uid"),
	}
	models, _, err := BuildSecretsIAMTrustChainReadModels(envelopes)
	if err != nil {
		t.Fatalf("BuildSecretsIAMTrustChainReadModels() error = %v", err)
	}
	if got := len(models.VaultCloudBridges); got != 1 {
		t.Fatalf("VaultCloudBridges len = %d, want 1: %#v", got, models.PostureGaps)
	}
	bridge := models.VaultCloudBridges[0]
	if bridge.CloudResourceUID != "gcp-sa-uid" || bridge.PrincipalKind != secretsIAMBridgePrincipalGCP || bridge.AuthMethod != "gcp" {
		t.Fatalf("bridge = %#v", bridge)
	}
}

func TestVaultGCPAuthRoleBridgeAmbiguousAndWildcard(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		vaultCloudRoleFact("gcp", map[string]any{"bound_gcp_service_accounts": []string{"a@proj.iam.gserviceaccount.com", "*"}}),
		gcpTrustFact("gcp-trust-a", "a@proj.iam.gserviceaccount.com", "gcp-sa-uid-1"),
		gcpTrustFact("gcp-trust-b", "a@proj.iam.gserviceaccount.com", "gcp-sa-uid-2"),
	}
	models, _, err := BuildSecretsIAMTrustChainReadModels(envelopes)
	if err != nil {
		t.Fatalf("BuildSecretsIAMTrustChainReadModels() error = %v", err)
	}
	if got := len(models.VaultCloudBridges); got != 0 {
		t.Fatalf("VaultCloudBridges len = %d, want 0", got)
	}
	gaps := postureGapTypes(models)
	for _, want := range []string{"ambiguous_bound_principal_resource", "wildcard_bound_principal"} {
		if _, ok := gaps[want]; !ok {
			t.Fatalf("gap %q missing: %#v", want, models.PostureGaps)
		}
	}
}

// TestGCPServiceAccountEmailDigestMatchesCollector pins the reducer's digest
// to the retired collector emitter's golden values, so a bound email still
// joins the trust policy built from the same ServiceAccount asset by the
// satellite emitter that now owns the posture surface.
func TestGCPServiceAccountEmailDigestMatchesCollector(t *testing.T) {
	t.Parallel()
	for email, want := range map[string]string{
		"a@proj.iam.gserviceaccount.com":        "sha256:d5a2f4ccd495ec630e48c7fe46ce60e4d0e62dc266162e3439c5c13a953ca69a",
		"  MiXed@Proj.iam.gserviceaccount.com ": "sha256:3e7234e81fcd455f297ea4d54e1d2e1100021246c50f8ffaa41edb688bcdd8d6",
		"":                                      "",
	} {
		if got := GCPServiceAccountEmailDigest(email); got != want {
			t.Fatalf("digest(%q) = %q, collector golden = %q", email, got, want)
		}
	}
}
