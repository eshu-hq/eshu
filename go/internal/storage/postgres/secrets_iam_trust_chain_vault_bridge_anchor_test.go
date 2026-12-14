// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
	"github.com/eshu-hq/eshu/go/internal/reducer/secretsiam"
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
