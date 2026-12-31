// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package trustchain

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	secretsiam "github.com/eshu-hq/eshu/go/internal/reducer/security/secret/access"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

// TestVaultCloudAuthRoleContributesBridgeAnchors proves a Vault AWS/GCP auth
// role expands the trust-chain load to the exact bound principals: the AWS ARN
// (aws_iam_principal) and the GCP email digest (gcp_iam_trust_policy). A
// wildcard binding contributes no anchor (#12263).
func TestVaultCloudAuthRoleContributesBridgeAnchors(t *testing.T) {
	t.Parallel()

	version, _ := factsidentity.SecretsIAMSchemaVersion(factsidentity.VaultAuthRoleFactKind)
	anchors := emptySecretsIAMTrustChainAnchors()
	err := anchors.addEnvelope(facts.Envelope{
		FactID:        "vault-role",
		FactKind:      factsidentity.VaultAuthRoleFactKind,
		SchemaVersion: version,
		ObservedAt:    time.Date(2026, time.June, 2, 12, 0, 0, 0, time.UTC),
		Payload: map[string]any{
			"role_join_key":              "sha256:role",
			"auth_method":                "aws",
			"bound_aws_arns":             []any{"arn:aws:iam::123456789012:role/ci", "arn:aws:iam::123456789012:role/*"},
			"bound_gcp_service_accounts": []any{"Deployer@proj.iam.gserviceaccount.com", "*"},
		},
	})
	if err != nil {
		t.Fatalf("addEnvelope() error = %v", err)
	}
	if got := anchors.roleARNs.values(); len(got) != 1 || got[0] != "arn:aws:iam::123456789012:role/ci" {
		t.Fatalf("roleARNs = %v, want only the exact bound ARN", got)
	}
	want := secretsiam.GCPServiceAccountEmailDigest("deployer@proj.iam.gserviceaccount.com")
	if got := anchors.gcpServiceAccountEmailDigests.values(); len(got) != 1 || got[0] != want {
		t.Fatalf("gcpServiceAccountEmailDigests = %v, want [%s]", got, want)
	}
}

func TestSecretsIAMTrustChainExpansionSupportsKVv2MountAndReverseCloudVaultBridges(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"fact.payload->'bound_aws_arns' ?| $2::text[]",
		"fact.payload->'bound_gcp_service_accounts'",
		"trim(both '/' from COALESCE(fact.payload->>'mount_path', ''))",
	} {
		if !strings.Contains(secretsIAMTrustChainExpansionSelect, want) {
			t.Fatalf("secretsIAMTrustChainExpansionSelect missing %q:\n%s", want, secretsIAMTrustChainExpansionSelect)
		}
	}
}

func TestLoadSecretsIAMTrustChainEvidenceReverseAWSAndKVv2GlobExpansion(t *testing.T) {
	t.Parallel()

	const roleARN = "arn:aws:iam::123456789012:role/ci"
	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			// Seed: aws-scope principal only (runs AFTER vault-scope).
			{Data: [][]any{
				secretsIAMTrustChainFactRow(
					"aws-principal",
					"aws-scope",
					"aws-gen",
					factsidentity.AWSIAMPrincipalFactKind,
					`{"provider":"aws","collector_instance_id":"c1","redaction_policy_version":"v1","principal_arn":"arn:aws:iam::123456789012:role/ci","principal_type":"aws_iam_role","account_id":"123456789012","region":"us-east-1"}`,
				),
			}},
			// Pass 1: reverse-order Vault AWS auth role.
			{Data: [][]any{
				secretsIAMTrustChainFactRow(
					"vault-role",
					"vault-scope",
					"vault-gen",
					factsidentity.VaultAuthRoleFactKind,
					`{"role_join_key":"sha256:role-ci","auth_method":"aws","bound_aws_arns":["arn:aws:iam::123456789012:role/ci"],"token_policy_join_keys":["sha256:pol-ci"]}`,
				),
			}},
			// Pass 2: Vault ACL policy with KV v2 glob rule (path_fingerprint hashes rule path, NOT kv path).
			{Data: [][]any{
				secretsIAMTrustChainFactRow(
					"vault-pol",
					"vault-scope",
					"vault-gen",
					factsidentity.VaultACLPolicyFactKind,
					`{"policy_join_key":"sha256:pol-ci","vault_cluster_id":"vc-1","rules":[{"path":"secret/data/app/*","path_fingerprint":"sha256:rule-glob","capabilities":["read"]}]}`,
				),
			}},
			// Pass 3: Vault KV metadata loaded via (vault_cluster_id, mount_path) anchor.
			{Data: [][]any{
				secretsIAMTrustChainFactRow(
					"vault-kv",
					"vault-kv-scope",
					"vault-kv-gen",
					factsidentity.VaultKVMetadataFactKind,
					`{"mount_join_key":"sha256:mnt-secret","kv_path_fingerprint":"sha256:kv-app-api","vault_cluster_id":"vc-1","mount_path":"secret/","kv_path":"app/api"}`,
				),
			}},
			// Pass 4: empty.
			{Data: nil},
		},
	}
	store := newTestEvidenceLoader(db)
	envelopes, stats, err := store.LoadSecretsIAMTrustChainEvidence(context.Background(), reducercontract.Intent{
		ScopeID:      "aws-scope",
		GenerationID: "aws-gen",
		Domain:       reducer.DomainSecretsIAMTrustChain,
	})
	if err != nil {
		t.Fatalf("LoadSecretsIAMTrustChainEvidence() error = %v", err)
	}
	if stats.LoadedFactCount != 4 || len(envelopes) != 4 {
		t.Fatalf("loaded = %d (%d envelopes), want 4", stats.LoadedFactCount, len(envelopes))
	}
	if len(db.Queries) < 4 {
		t.Fatalf("queries = %d, want >= 4", len(db.Queries))
	}
	if !slices.Contains(stringsArg(t, db.Queries[1].Args[1]), roleARN) {
		t.Fatalf("pass 1 roleARNs = %#v, want %q", db.Queries[1].Args[1], roleARN)
	}
	if len(db.Queries[3].Args) < 8 || !slices.Contains(stringsArg(t, db.Queries[3].Args[7]), "vc-1|secret") {
		t.Fatalf("pass 3 vaultKVClusterMounts = %#v, want vc-1|secret", db.Queries[3].Args)
	}
}

func TestLoadSecretsIAMTrustChainEvidenceReverseGCPFiltersUnmatchedVaultRoles(t *testing.T) {
	t.Parallel()

	email := "deployer@proj.iam.gserviceaccount.com"
	digest := secretsiam.GCPServiceAccountEmailDigest(email)
	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			// Seed: gcp-scope trust policy only (runs AFTER vault-scope).
			{Data: [][]any{
				secretsIAMTrustChainFactRow(
					"gcp-trust",
					"gcp-scope",
					"gcp-gen",
					factsidentity.GCPIAMTrustPolicyFactKind,
					`{"provider":"gcp","collector_instance_id":"c1","redaction_policy_version":"v1","target_principal_fingerprint":"sha256:sa-fp","target_service_account_email_digest":"`+digest+`","role":"roles/iam.workloadIdentityUser","impersonation_mode":"workload_identity"}`,
				),
			}},
			// Pass 1: two GCP Vault auth roles returned by cardinality($7) > 0; only one matches digest.
			{Data: [][]any{
				secretsIAMTrustChainFactRow(
					"vault-role-match",
					"vault-scope",
					"vault-gen",
					factsidentity.VaultAuthRoleFactKind,
					`{"role_join_key":"sha256:role-gcp-match","auth_method":"gcp","bound_gcp_service_accounts":["Deployer@proj.iam.gserviceaccount.com"],"token_policy_join_keys":["sha256:pol-match"]}`,
				),
				secretsIAMTrustChainFactRow(
					"vault-role-other",
					"vault-scope",
					"vault-gen",
					factsidentity.VaultAuthRoleFactKind,
					`{"role_join_key":"sha256:role-gcp-other","auth_method":"gcp","bound_gcp_service_accounts":["unrelated@other.iam.gserviceaccount.com"],"token_policy_join_keys":["sha256:pol-other"]}`,
				),
			}},
			// Pass 2: empty.
			{Data: nil},
		},
	}
	store := newTestEvidenceLoader(db)
	envelopes, _, err := store.LoadSecretsIAMTrustChainEvidence(context.Background(), reducercontract.Intent{
		ScopeID:      "gcp-scope",
		GenerationID: "gcp-gen",
		Domain:       reducer.DomainSecretsIAMTrustChain,
	})
	if err != nil {
		t.Fatalf("LoadSecretsIAMTrustChainEvidence() error = %v", err)
	}
	ids := make([]string, 0, len(envelopes))
	for _, env := range envelopes {
		ids = append(ids, env.FactID)
	}
	if !slices.Contains(ids, "vault-role-match") || slices.Contains(ids, "vault-role-other") {
		t.Fatalf("loaded fact IDs = %v, want vault-role-match and NOT vault-role-other", ids)
	}
	if len(db.Queries) < 3 {
		t.Fatalf("queries = %d, want >= 3", len(db.Queries))
	}
	pass2Policies := stringsArg(t, db.Queries[2].Args[3])
	if !slices.Equal(pass2Policies, []string{"sha256:pol-match"}) {
		t.Fatalf("pass 2 vaultPolicyJoinKeys = %v, want only [sha256:pol-match]", pass2Policies)
	}
}
