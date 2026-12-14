// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secretsiam

import "github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"

// secretsIAMVaultK8sChainKind is the ChainID kind for a Kubernetes
// ServiceAccount that authenticates to a Vault Kubernetes auth role directly,
// with no exact AWS identity hop in between (#12263).
const secretsIAMVaultK8sChainKind = "vault_k8s_identity_trust_chain" // #nosec G101 -- chain_kind label string, not a credential

// secretsIAMVaultPairKey identifies one (workload, Vault auth role) pair. An
// exact AWS chain that already carries the pair suppresses the Vault-Kubernetes
// chain for it, so a workload never gets two chains to the same Vault role.
func secretsIAMVaultPairKey(workloadObjectID, vaultRoleJoinKey string) string {
	return workloadObjectID + "\x00" + vaultRoleJoinKey
}

// secretsIAMVaultK8sChainsForServiceAccount emits one Vault-Kubernetes chain
// per (workload, Vault auth role) pair that no exact AWS chain covers. This is
// the chain a Vault-only Kubernetes ServiceAccount (or a GCP Workload Identity
// one) gets: the Vault Kubernetes auth role binds the ServiceAccount join key
// exactly, so the workload can log in to Vault with its projected token.
func secretsIAMVaultK8sChainsForServiceAccount(
	serviceAccountKey string,
	workloads []secretsIAMWorkload,
	vaultRoles []secretsIAMVaultRole,
	covered map[string]bool,
	index secretsIAMIndex,
) ([]SecretsIAMIdentityTrustChain, []SecretsIAMSecretAccessPath, []SecretsIAMPostureGap) {
	var chains []SecretsIAMIdentityTrustChain
	var paths []SecretsIAMSecretAccessPath
	var gaps []SecretsIAMPostureGap
	for _, vaultRole := range vaultRoles {
		for _, workload := range workloads {
			workloadObjectID := stringOrEmpty(workload.decoded.WorkloadObjectID)
			if covered[secretsIAMVaultPairKey(workloadObjectID, vaultRole.decoded.RoleJoinKey)] {
				continue
			}
			chain := secretsIAMVaultK8sChain(serviceAccountKey, workload, vaultRole)
			chains = append(chains, chain)
			chainPaths, pathGaps := secretsIAMVaultPaths(chain, vaultRole, index)
			paths = append(paths, chainPaths...)
			gaps = append(gaps, pathGaps...)
		}
	}
	return chains, paths, gaps
}

// secretsIAMVaultK8sChain builds the Vault-Kubernetes chain row. The IAM and
// GCP fields stay empty: this chain has no cloud identity hop. It is exact only
// when the auth role binds the ServiceAccount join key exactly; a wildcard
// selector makes it partial. buildSecretsIAMIndex keeps wildcard roles out of
// index.vaultRoles today, so the partial branch guards a future index change
// rather than a reachable state.
func secretsIAMVaultK8sChain(
	serviceAccountKey string,
	workload secretsIAMWorkload,
	vaultRole secretsIAMVaultRole,
) SecretsIAMIdentityTrustChain {
	state, confidence := SecretsIAMTrustChainStateExact, "exact"
	if boolOrFalse(vaultRole.decoded.BoundServiceAccountSelectorWildcard) {
		state, confidence = SecretsIAMTrustChainStatePartial, "partial"
	}
	workloadObjectID := stringOrEmpty(workload.decoded.WorkloadObjectID)
	return SecretsIAMIdentityTrustChain{
		ChainID:               secretsIAMID(secretsIAMVaultK8sChainKind, serviceAccountKey, workloadObjectID, vaultRole.decoded.RoleJoinKey),
		State:                 state,
		Confidence:            confidence,
		ServiceAccountJoinKey: serviceAccountKey,
		WorkloadObjectID:      workloadObjectID,
		WorkloadKind:          stringOrEmpty(workload.decoded.WorkloadKind),
		VaultRoleJoinKey:      vaultRole.decoded.RoleJoinKey,
		VaultMountJoinKey:     stringOrEmpty(vaultRole.decoded.MountJoinKey),
		VaultPolicyJoinKeys:   vaultRole.decoded.TokenPolicyJoinKeys,
		EvidenceFactIDs:       payloadcore.UniqueSortedStrings([]string{workload.env.FactID, vaultRole.env.FactID}),
		SourceScopes:          payloadcore.UniqueSortedStrings([]string{workload.env.ScopeID, vaultRole.env.ScopeID}),
		SourceGenerations:     payloadcore.UniqueSortedStrings([]string{workload.env.GenerationID, vaultRole.env.GenerationID}),
	}
}
