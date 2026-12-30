// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package access

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
)

func vaultPathPayload(accessSegment string) map[string]any {
	return map[string]any{
		"scope_id": "scope-1", "generation_id": "gen-1", "confidence": "exact", "state": "exact",
		"vault_policy_join_key": "sha256:policy", "vault_mount_join_key": "sha256:mount",
		"kv_path_fingerprint": "sha256:kv", "capabilities": []string{"read"},
		"match_basis": secretsIAMVaultMatchPlaintextGlob, "access_segment": accessSegment,
		"evidence_fact_ids": []string{"f1"},
	}
}

// TestExtractMetadataAccessNeverGrantsSecretRead proves a rule that governs
// only the KV v2 metadata endpoint does not project GRANTS_SECRET_READ.
func TestExtractMetadataAccessNeverGrantsSecretRead(t *testing.T) {
	t.Parallel()
	rows := ExtractSecretsIAMGraphRows([]facts.Envelope{exactPathFact(vaultPathPayload(secretsIAMVaultAccessMetadata))})
	if len(rows.GrantsSecretReadEdges) != 0 || len(rows.SecretMetadataPathNodes) != 0 {
		t.Fatalf("metadata access projected %d grants / %d path nodes, want none", len(rows.GrantsSecretReadEdges), len(rows.SecretMetadataPathNodes))
	}
	if got := rows.Tally.SkippedByReason[secretsIAMSkipMetadataAccess]; got != 1 {
		t.Fatalf("skip %q = %d, want 1", secretsIAMSkipMetadataAccess, got)
	}
}

// TestExtractDataAccessGrantsSecretRead proves data access and the legacy
// empty segment both still project GRANTS_SECRET_READ.
func TestExtractDataAccessGrantsSecretRead(t *testing.T) {
	t.Parallel()
	for _, segment := range []string{secretsIAMVaultAccessData, ""} {
		rows := ExtractSecretsIAMGraphRows([]facts.Envelope{exactPathFact(vaultPathPayload(segment))})
		if len(rows.GrantsSecretReadEdges) != 1 {
			t.Fatalf("segment %q: GRANTS_SECRET_READ edges = %d, want 1", segment, len(rows.GrantsSecretReadEdges))
		}
	}
}

func vaultCloudBridgeFact(state string) facts.Envelope {
	return facts.Envelope{FactKind: secretsIAMVaultCloudBridgeFactKind, Payload: map[string]any{
		"scope_id": "scope-1", "generation_id": "gen-1", "confidence": "exact", "state": state,
		"bridge_id": "vault_cloud_bridge:1", "vault_role_join_key": "sha256:role",
		"vault_mount_join_key": "sha256:auth-mount", "vault_policy_join_keys": []string{"sha256:policy"},
		"cloud_resource_uid": "cr-uid-iam-role", "principal_kind": secretsIAMBridgePrincipalAWS,
		"auth_method": "aws", "match_basis": secretsIAMBridgeMatchExactBoundPrincipal,
		"evidence_fact_ids": []string{"f1"},
	}}
}

// TestExtractVaultCloudBridgeEmitsAuthenticatesEdgeFromCloudResource proves an
// exact bridge projects the VaultAuthRole node, the CloudResource-sourced
// AUTHENTICATES_TO_VAULT_ROLE edge, and the role's policy edges, with no
// ServiceAccount node.
func TestExtractVaultCloudBridgeEmitsAuthenticatesEdgeFromCloudResource(t *testing.T) {
	t.Parallel()
	rows := ExtractSecretsIAMGraphRows([]facts.Envelope{vaultCloudBridgeFact("exact")})
	if len(rows.ServiceAccountNodes) != 0 || len(rows.AuthenticatesVaultRoleEdges) != 0 {
		t.Fatalf("bridge projected ServiceAccount rows: %+v / %+v", rows.ServiceAccountNodes, rows.AuthenticatesVaultRoleEdges)
	}
	if len(rows.VaultAuthRoleNodes) != 1 || len(rows.VaultPolicyNodes) != 1 || len(rows.UsesVaultPolicyEdges) != 1 {
		t.Fatalf("role/policy rows = %d/%d/%d, want 1/1/1", len(rows.VaultAuthRoleNodes), len(rows.VaultPolicyNodes), len(rows.UsesVaultPolicyEdges))
	}
	if len(rows.CloudAuthenticatesVaultRoleEdges) != 1 {
		t.Fatalf("cloud AUTHENTICATES_TO_VAULT_ROLE edges = %+v, want 1", rows.CloudAuthenticatesVaultRoleEdges)
	}
	edge := rows.CloudAuthenticatesVaultRoleEdges[0]
	for key, want := range map[string]any{
		"cloud_resource_uid": "cr-uid-iam-role", "vault_auth_role_uid": "sha256:role",
		"principal_kind": secretsIAMBridgePrincipalAWS, "auth_method": "aws",
		"match_basis": secretsIAMBridgeMatchExactBoundPrincipal, "evidence_source": SecretsIAMGraphEvidenceSource,
	} {
		if edge[key] != want {
			t.Fatalf("edge[%q] = %v, want %v", key, edge[key], want)
		}
	}
}

func TestExtractNonExactVaultCloudBridgeWritesNothing(t *testing.T) {
	t.Parallel()
	rows := ExtractSecretsIAMGraphRows([]facts.Envelope{vaultCloudBridgeFact("partial")})
	if len(rows.CloudAuthenticatesVaultRoleEdges) != 0 || len(rows.VaultAuthRoleNodes) != 0 {
		t.Fatalf("non-exact bridge projected rows")
	}
	if rows.Tally.SkippedByReason[secretsIAMSkipNonExactState] != 1 {
		t.Fatalf("skips = %v", rows.Tally.SkippedByReason)
	}
}

func TestVaultCloudBridgePayloadCarriesBridgeFields(t *testing.T) {
	t.Parallel()
	payload := secretsIAMVaultCloudBridgePayload(SecretsIAMTrustChainWrite{ScopeID: "s", GenerationID: "g"}, SecretsIAMVaultCloudBridge{
		BridgeID: "b", State: SecretsIAMTrustChainStateExact, Confidence: "exact", VaultRoleJoinKey: "r",
		CloudResourceUID: "c", PrincipalKind: secretsIAMBridgePrincipalGCP, AuthMethod: "gcp",
		MatchBasis: secretsIAMBridgeMatchExactBoundPrincipal, VaultPolicyJoinKeys: []string{"p2", "p1"},
	})
	for key, want := range map[string]any{
		"bridge_id": "b", "state": "exact", "vault_role_join_key": "r", "cloud_resource_uid": "c",
		"principal_kind": secretsIAMBridgePrincipalGCP, "auth_method": "gcp", "model_kind": "vault_cloud_bridge",
	} {
		if payload[key] != want {
			t.Fatalf("payload[%q] = %v, want %v", key, payload[key], want)
		}
	}
}

// recordingKeyspaceLookup records every keyspace and uid set it is asked for.
type recordingKeyspaceLookup struct {
	asked map[readiness.Keyspace][]string
}

func (l *recordingKeyspaceLookup) MissingUIDs(_ context.Context, keyspace readiness.Keyspace, uids []string) ([]string, error) {
	if l.asked == nil {
		l.asked = map[readiness.Keyspace][]string{}
	}
	l.asked[keyspace] = append(l.asked[keyspace], uids...)
	return nil, nil
}

// TestGraphProjectionWritesVaultCloudBridgeAndGatesItsCloudResource proves the
// handler loads bridge facts, gates on the bridge's CloudResource endpoint, and
// writes the CloudResource-sourced edge.
func TestGraphProjectionWritesVaultCloudBridgeAndGatesItsCloudResource(t *testing.T) {
	t.Parallel()

	loader := fakeFactLoader{envelopes: []facts.Envelope{vaultCloudBridgeFact("exact")}}
	writer := &recordingGraphWriter{}
	lookup := &recordingKeyspaceLookup{}
	h := presenceProjectionHandler(loader, writer, lookup)
	if _, err := h.Handle(context.Background(), graphProjectionIntent()); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if got := lookup.asked[readiness.KeyspaceCloudResourceUID]; len(got) != 1 || got[0] != "cr-uid-iam-role" {
		t.Fatalf("CloudResource readiness asked for %v, want the bridge uid", got)
	}
	if len(writer.cloudAuthenticatesEdges) != 1 || len(writer.cloudAuthenticatesEdges[0]) != 1 {
		t.Fatalf("cloud AUTHENTICATES_TO_VAULT_ROLE writes = %v, want one row", writer.cloudAuthenticatesEdges)
	}
	if len(writer.vaultAuthRoleNodes) != 1 {
		t.Fatalf("VaultAuthRole node writes = %v, want one batch", writer.vaultAuthRoleNodes)
	}
}
