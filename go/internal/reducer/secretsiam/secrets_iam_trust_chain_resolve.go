// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secretsiam

import (
	"github.com/eshu-hq/eshu/go/internal/facts"
	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

// secretsIAMExactChains walks the pre-decoded secretsIAMIndex (built by
// buildSecretsIAMIndex in secrets_iam_trust_chain_build.go) and resolves every
// exact workload-to-secret trust chain, secret access path, and posture gap.
// It is a pure function over the index so exact, partial, stale, and
// unsupported behavior can be proven without Postgres, graph, or provider
// calls.
func secretsIAMExactChains(index secretsIAMIndex) (
	[]SecretsIAMIdentityTrustChain,
	[]SecretsIAMSecretAccessPath,
	[]SecretsIAMPostureGap,
) {
	var chains []SecretsIAMIdentityTrustChain
	var paths []SecretsIAMSecretAccessPath
	var gaps []SecretsIAMPostureGap
	for serviceAccountKey, accounts := range index.serviceAccounts {
		workloads := index.workloads[serviceAccountKey]
		if len(workloads) == 0 {
			gaps = append(gaps, secretsIAMGap(
				"missing_workload_identity_use",
				SecretsIAMTrustChainStateUnresolved,
				"service account has no workload identity-use evidence",
				serviceAccountKey,
				serviceAccountFactIDs(accounts),
				[]string{"k8s_workload_identity_use"},
				nil,
			))
			continue
		}
		gcpChains, gcpPaths, gcpGaps := secretsIAMGCPExactChainsForServiceAccount(serviceAccountKey, workloads, index)
		chains = append(chains, gcpChains...)
		paths = append(paths, gcpPaths...)
		gaps = append(gaps, gcpGaps...)
		hasGCPBinding := len(index.gcpK8sBindings[serviceAccountKey]) > 0
		roles := index.irsa[serviceAccountKey]
		vaultRoles := index.vaultRoles[serviceAccountKey]
		if len(vaultRoles) == 0 {
			// GCP Workload Identity service accounts stay on the GCP lane
			// alone, exactly as before: no direct AWS chain and no
			// missing-hop gap, even when IRSA evidence is also present.
			if len(gcpChains) > 0 || hasGCPBinding {
				continue
			}
			if len(roles) == 0 {
				gaps = append(gaps, secretsIAMGap(
					"missing_identity_provider_hop",
					SecretsIAMTrustChainStateUnresolved,
					"service account is missing IAM role or Vault Kubernetes auth-role evidence",
					serviceAccountKey,
					serviceAccountFactIDs(accounts),
					[]string{"eks_irsa_annotation", "vault_auth_role"},
					nil,
				))
				continue
			}
			// No Vault hop, but the service account carries AWS IAM-role
			// evidence: fall through to the role loop, which emits one
			// direct AWS chain per (workload, role) instead of stopping
			// here. The principal and exact-trust checks are unchanged.
		}
		// covered records the (workload, Vault role) pairs an exact AWS chain
		// carries, so the Vault-Kubernetes chain below fills only the rest.
		covered := map[string]bool{}
		for _, roleEvidence := range roles {
			roleARN := roleEvidence.roleARN
			principals := index.iamPrincipals[roleARN]
			if len(principals) == 0 {
				gaps = append(gaps, secretsIAMGap(
					"missing_iam_principal",
					SecretsIAMTrustChainStateUnresolved,
					"IAM role principal fact is missing",
					serviceAccountKey,
					[]string{roleEvidence.env.FactID},
					[]string{"aws_iam_principal"},
					nil,
				))
				continue
			}
			trust, ok := exactIAMRoleTrust(roleEvidence, index.iamTrusts[roleARN])
			if !ok {
				gaps = append(gaps, secretsIAMGap(
					"missing_exact_iam_trust",
					SecretsIAMTrustChainStatePartial,
					"IAM role trust did not carry an exact matching IRSA subject or EKS Pod Identity service principal",
					serviceAccountKey,
					[]string{roleEvidence.env.FactID},
					[]string{"aws_iam_trust_policy"},
					nil,
				))
				continue
			}
			roleUID := secretsIAMRoleCloudResourceUID(roleARN, principals)
			if len(vaultRoles) == 0 {
				for _, workload := range workloads {
					chains = append(chains, secretsIAMDirectAWSChain(serviceAccountKey, workload, roleEvidence, trust, roleUID))
				}
				continue
			}
			for _, vaultRole := range vaultRoles {
				for _, workload := range workloads {
					chain := secretsIAMChain(serviceAccountKey, workload, roleEvidence, trust, vaultRole, roleUID)
					chains = append(chains, chain)
					covered[secretsIAMVaultPairKey(chain.WorkloadObjectID, chain.VaultRoleJoinKey)] = true
					chainPaths, pathGaps := secretsIAMVaultPaths(chain, vaultRole, index)
					paths = append(paths, chainPaths...)
					gaps = append(gaps, pathGaps...)
				}
			}
		}
		k8sChains, k8sPaths, k8sGaps := secretsIAMVaultK8sChainsForServiceAccount(serviceAccountKey, workloads, vaultRoles, covered, index)
		chains = append(chains, k8sChains...)
		paths = append(paths, k8sPaths...)
		gaps = append(gaps, k8sGaps...)
	}
	return chains, paths, gaps
}

func exactIAMRoleTrust(roleEvidence secretsIAMIRSA, trusts []facts.Envelope) (facts.Envelope, bool) {
	if roleEvidence.env.FactKind == factsidentity.EKSPodIdentityAssociationFactKind {
		return exactPodIdentityTrust(trusts)
	}
	return exactWebIdentityTrust(roleEvidence, trusts)
}

func exactPodIdentityTrust(trusts []facts.Envelope) (facts.Envelope, bool) {
	for _, trust := range trusts {
		if payloadcore.PayloadString(trust.Payload, "effect") != "Allow" {
			continue
		}
		if !secretsIAMContainsLower(payloadcore.PayloadStrings(trust.Payload, "", "actions"), "sts:assumerole") {
			continue
		}
		if secretsIAMContainsString(payloadcore.PayloadStrings(trust.Payload, "", "assume_principals"), "pods.eks.amazonaws.com") {
			return trust, true
		}
	}
	return facts.Envelope{}, false
}

func exactWebIdentityTrust(roleEvidence secretsIAMIRSA, trusts []facts.Envelope) (facts.Envelope, bool) {
	subject := roleEvidence.webIdentitySubjectFingerprint
	if subject == "" {
		return facts.Envelope{}, false
	}
	for _, trust := range trusts {
		if payloadcore.PayloadBool(trust.Payload, "web_identity_subject_wildcard") {
			continue
		}
		if payloadcore.PayloadString(trust.Payload, "effect") != "Allow" {
			continue
		}
		if !secretsIAMContainsLower(payloadcore.PayloadStrings(trust.Payload, "", "actions"), "sts:assumerolewithwebidentity") {
			continue
		}
		if secretsIAMContainsString(payloadcore.PayloadStrings(trust.Payload, "", "web_identity_subject_fingerprints"), subject) {
			return trust, true
		}
	}
	return facts.Envelope{}, false
}

func secretsIAMChain(
	serviceAccountKey string,
	workload secretsIAMWorkload,
	roleEvidence secretsIAMIRSA,
	trust facts.Envelope,
	vaultRole secretsIAMVaultRole,
	iamRoleCloudResourceUID string,
) SecretsIAMIdentityTrustChain {
	roleFingerprint := secretsIAMFingerprint("iam_role", roleEvidence.roleARN)
	policyKeys := vaultRole.decoded.TokenPolicyJoinKeys
	workloadObjectID := stringOrEmpty(workload.decoded.WorkloadObjectID)
	evidence := []string{workload.env.FactID, roleEvidence.env.FactID, trust.FactID, vaultRole.env.FactID}
	return SecretsIAMIdentityTrustChain{
		ChainID:                 secretsIAMID("identity_trust_chain", serviceAccountKey, workloadObjectID, roleFingerprint, vaultRole.decoded.RoleJoinKey),
		State:                   SecretsIAMTrustChainStateExact,
		Confidence:              "exact",
		ServiceAccountJoinKey:   serviceAccountKey,
		WorkloadObjectID:        workloadObjectID,
		WorkloadKind:            stringOrEmpty(workload.decoded.WorkloadKind),
		IAMRoleFingerprint:      roleFingerprint,
		IAMRoleCloudResourceUID: iamRoleCloudResourceUID,
		IAMRoleAssumeMode:       secretsIAMRoleAssumeMode(roleEvidence.env.FactKind),
		VaultRoleJoinKey:        vaultRole.decoded.RoleJoinKey,
		VaultMountJoinKey:       stringOrEmpty(vaultRole.decoded.MountJoinKey),
		VaultPolicyJoinKeys:     policyKeys,
		EvidenceFactIDs:         payloadcore.UniqueSortedStrings(evidence),
		SourceScopes:            payloadcore.UniqueSortedStrings([]string{workload.env.ScopeID, roleEvidence.env.ScopeID, trust.ScopeID, vaultRole.env.ScopeID}),
		SourceGenerations:       payloadcore.UniqueSortedStrings([]string{workload.env.GenerationID, roleEvidence.env.GenerationID, trust.GenerationID, vaultRole.env.GenerationID}),
	}
}

// secretsIAMDirectAWSChainKind is the ChainID kind for a workload that
// assumes an AWS IAM role directly (EKS IRSA or Pod Identity) with no Vault
// hop in between.
const secretsIAMDirectAWSChainKind = "aws_direct_identity_trust_chain" // #nosec G101 -- chain_kind label string, not a credential

// secretsIAMDirectAWSChain builds the direct AWS chain row: the Vault join
// keys stay empty and no Vault secret-access paths hang off it, so the
// graph projection writes only the service-account use and IAM-role assume
// edges. The ChainID kind is distinct from the Vault chain's, so a direct
// chain can never collide with (or renumber) a Vault-present chain.
func secretsIAMDirectAWSChain(
	serviceAccountKey string,
	workload secretsIAMWorkload,
	roleEvidence secretsIAMIRSA,
	trust facts.Envelope,
	iamRoleCloudResourceUID string,
) SecretsIAMIdentityTrustChain {
	roleFingerprint := secretsIAMFingerprint("iam_role", roleEvidence.roleARN)
	workloadObjectID := stringOrEmpty(workload.decoded.WorkloadObjectID)
	evidence := []string{workload.env.FactID, roleEvidence.env.FactID, trust.FactID}
	return SecretsIAMIdentityTrustChain{
		ChainID:                 secretsIAMID(secretsIAMDirectAWSChainKind, serviceAccountKey, workloadObjectID, roleFingerprint),
		State:                   SecretsIAMTrustChainStateExact,
		Confidence:              "exact",
		ServiceAccountJoinKey:   serviceAccountKey,
		WorkloadObjectID:        workloadObjectID,
		WorkloadKind:            stringOrEmpty(workload.decoded.WorkloadKind),
		IAMRoleFingerprint:      roleFingerprint,
		IAMRoleCloudResourceUID: iamRoleCloudResourceUID,
		IAMRoleAssumeMode:       secretsIAMRoleAssumeMode(roleEvidence.env.FactKind),
		EvidenceFactIDs:         payloadcore.UniqueSortedStrings(evidence),
		SourceScopes:            payloadcore.UniqueSortedStrings([]string{workload.env.ScopeID, roleEvidence.env.ScopeID, trust.ScopeID}),
		SourceGenerations:       payloadcore.UniqueSortedStrings([]string{workload.env.GenerationID, roleEvidence.env.GenerationID, trust.GenerationID}),
	}
}

func secretsIAMCoverageGaps(envelopes []facts.Envelope) []SecretsIAMPostureGap {
	gaps := make([]SecretsIAMPostureGap, 0, len(envelopes))
	for _, envelope := range envelopes {
		state := secretsIAMStateFromSourceState(payloadcore.PayloadString(envelope.Payload, "source_state"))
		gapType := "partial_source_coverage"
		if state == SecretsIAMTrustChainStateUnsupported {
			gapType = "unsupported_policy_layer"
		}
		gaps = append(gaps, secretsIAMGap(
			gapType,
			state,
			payloadcore.PayloadString(envelope.Payload, "warning_kind"),
			"",
			[]string{envelope.FactID},
			nil,
			[]string{payloadcore.PayloadString(envelope.Payload, "resource_scope")},
		))
	}
	return gaps
}

func secretsIAMStaleGenerationGaps(index secretsIAMIndex) []SecretsIAMPostureGap {
	var gaps []SecretsIAMPostureGap
	for serviceAccountKey, accounts := range index.serviceAccounts {
		for _, account := range accounts {
			for _, workload := range index.workloads[serviceAccountKey] {
				if account.env.ScopeID == workload.env.ScopeID && account.env.GenerationID != workload.env.GenerationID {
					gaps = append(gaps, secretsIAMGap(
						"stale_generation",
						SecretsIAMTrustChainStateStale,
						"ServiceAccount and workload identity-use evidence came from different generations",
						serviceAccountKey,
						[]string{account.env.FactID, workload.env.FactID},
						nil,
						nil,
					))
				}
			}
		}
	}
	return gaps
}
