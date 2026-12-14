// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secretsiam

import (
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

// secretsIAMSkipMissingBridgeEndpoint counts an exact Vault cloud bridge row
// that lacks its Vault role or CloudResource identity. It is never fabricated.
const secretsIAMSkipMissingBridgeEndpoint = "missing_vault_cloud_bridge_endpoint"

// addVaultCloudBridge projects one exact Vault cloud bridge: the
// SecretsIAMVaultAuthRole node, its policy nodes and USES_VAULT_POLICY edges,
// and CloudResource -[AUTHENTICATES_TO_VAULT_ROLE]-> VaultAuthRole. The
// CloudResource endpoint is only ever MATCHed by the writer; a missing node
// makes the edge a no-op. The role's GRANTS_SECRET_READ edges come from the
// bridge's secret access path facts, like a chain's.
func (b *secretsIAMGraphRowBuilder) addVaultCloudBridge(envelope facts.Envelope) {
	if payloadcore.PayloadString(envelope.Payload, "state") != string(SecretsIAMTrustChainStateExact) {
		b.tally.SkippedByReason[secretsIAMSkipNonExactState]++
		return
	}
	vaultRoleKey := payloadcore.PayloadString(envelope.Payload, "vault_role_join_key")
	cloudResourceUID := payloadcore.PayloadString(envelope.Payload, "cloud_resource_uid")
	if vaultRoleKey == "" || cloudResourceUID == "" {
		b.tally.SkippedByReason[secretsIAMSkipMissingBridgeEndpoint]++
		return
	}
	scopeID := payloadcore.PayloadString(envelope.Payload, "scope_id")
	generationID := payloadcore.PayloadString(envelope.Payload, "generation_id")
	confidence := payloadcore.PayloadString(envelope.Payload, "confidence")
	evidence := payloadcore.PayloadStrings(envelope.Payload, "", "evidence_fact_ids")

	b.putNode(b.vaultAuthRoles, secretsIAMLabelVaultAuthRole, map[string]any{
		"uid": vaultRoleKey, "vault_mount_join_key": payloadcore.PayloadString(envelope.Payload, "vault_mount_join_key"),
		"scope_id": scopeID, "generation_id": generationID,
		"evidence_source": SecretsIAMGraphEvidenceSource, "confidence": confidence,
	})
	b.putEdge(b.cloudAuthenticates, secretsIAMRelAuthenticatesVaultRole, cloudResourceUID, vaultRoleKey, map[string]any{
		"cloud_resource_uid": cloudResourceUID, "vault_auth_role_uid": vaultRoleKey,
		"principal_kind": secretsIAMBridgePrincipalKind(payloadcore.PayloadString(envelope.Payload, "principal_kind")),
		"auth_method":    secretsIAMBridgeAuthMethod(payloadcore.PayloadString(envelope.Payload, "auth_method")),
		"match_basis":    secretsIAMBridgeMatchExactBoundPrincipal,
		"scope_id":       scopeID, "generation_id": generationID,
		"evidence_source": SecretsIAMGraphEvidenceSource, "confidence": confidence,
		"evidence_fact_ids": evidence,
	})
	for _, policyKey := range payloadcore.PayloadStrings(envelope.Payload, "", "vault_policy_join_keys") {
		b.putNode(b.vaultPolicies, secretsIAMLabelVaultPolicy, map[string]any{
			"uid": policyKey, "scope_id": scopeID, "generation_id": generationID,
			"evidence_source": SecretsIAMGraphEvidenceSource, "confidence": confidence,
		})
		b.putEdge(b.usesVaultPolicy, secretsIAMRelUsesVaultPolicy, vaultRoleKey, policyKey, map[string]any{
			"vault_auth_role_uid": vaultRoleKey, "vault_policy_uid": policyKey,
			"scope_id": scopeID, "generation_id": generationID,
			"evidence_source": SecretsIAMGraphEvidenceSource, "confidence": confidence,
			"evidence_fact_ids": evidence,
		})
	}
}

// secretsIAMBridgePrincipalKind keeps the edge property inside its bounded
// enum; an unexpected read-model value becomes "".
func secretsIAMBridgePrincipalKind(kind string) string {
	switch kind {
	case secretsIAMBridgePrincipalAWS, secretsIAMBridgePrincipalGCP:
		return kind
	default:
		return ""
	}
}

// secretsIAMBridgeAuthMethod keeps the edge property inside its bounded enum.
func secretsIAMBridgeAuthMethod(method string) string {
	switch method {
	case "aws", "gcp":
		return method
	default:
		return ""
	}
}
