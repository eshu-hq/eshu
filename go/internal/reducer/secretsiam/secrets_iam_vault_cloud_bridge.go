// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secretsiam

import (
	"sort"
	"strings"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

// SecretsIAMVaultCloudBridge records a Vault AWS or GCP auth role that binds
// one cloud principal exactly, resolved to that principal's CloudResource uid
// (#12263). It lets the graph show CloudResource -[AUTHENTICATES_TO_VAULT_ROLE]->
// VaultAuthRole and the role's secret access paths without a Kubernetes
// ServiceAccount chain. Raw ARNs and emails are never stored; the CloudResource
// uid is the one-way node identity.
type SecretsIAMVaultCloudBridge struct {
	BridgeID            string
	State               SecretsIAMTrustChainState
	Confidence          string
	VaultRoleJoinKey    string
	VaultMountJoinKey   string
	VaultPolicyJoinKeys []string
	CloudResourceUID    string
	// PrincipalKind is aws_iam_principal or gcp_service_account.
	PrincipalKind string
	// AuthMethod is the Vault auth method: aws or gcp.
	AuthMethod string
	// MatchBasis is always exact_bound_principal.
	MatchBasis        string
	EvidenceFactIDs   []string
	SourceScopes      []string
	SourceGenerations []string
}

// Bounded principal_kind values on a Vault cloud bridge (#12263).
const (
	secretsIAMBridgePrincipalAWS = "aws_iam_principal"   // #nosec G101 -- principal_kind label string, not a credential
	secretsIAMBridgePrincipalGCP = "gcp_service_account" // #nosec G101 -- principal_kind label string, not a credential
	// secretsIAMBridgeMatchExactBoundPrincipal is the only match basis: the
	// auth role binds the principal exactly; wildcards never bridge.
	secretsIAMBridgeMatchExactBoundPrincipal = "exact_bound_principal" // #nosec G101 -- match_basis label string, not a credential
)

// awsIAMUserCloudResourceType is the CloudResource resource_type the AWS
// resource projection assigns to IAM users.
const awsIAMUserCloudResourceType = awsv1.ResourceTypeIAMUser

// bridgeCandidate is one CloudResource a bound principal resolved to, with the
// source facts that prove it.
type bridgeCandidate struct {
	uid      string
	evidence []string
	scopes   []string
	gens     []string
}

// secretsIAMVaultCloudBridges resolves Vault AWS and GCP auth roles to the
// CloudResource principal they bind exactly. Each resolved principal becomes a
// bridge row plus the secret access paths the role's policies grant, so the
// graph can show a cloud identity reaching Vault secrets without a Kubernetes
// ServiceAccount chain. A wildcard binding, a principal with no collected
// CloudResource, and a principal that resolves to more than one CloudResource
// each yield a posture gap instead of a bridge.
func secretsIAMVaultCloudBridges(index secretsIAMIndex) (
	[]SecretsIAMVaultCloudBridge,
	[]SecretsIAMSecretAccessPath,
	[]SecretsIAMPostureGap,
) {
	var bridges []SecretsIAMVaultCloudBridge
	var paths []SecretsIAMSecretAccessPath
	var gaps []SecretsIAMPostureGap
	seen := map[string]bool{}
	for _, role := range index.vaultAuthRoles {
		method := strings.ToLower(strings.TrimSpace(stringOrEmpty(role.decoded.AuthMethod)))
		var principalKind string
		var bound []string
		switch method {
		case "aws":
			principalKind, bound = secretsIAMBridgePrincipalAWS, role.decoded.BoundAWSARNs
		case "gcp":
			principalKind, bound = secretsIAMBridgePrincipalGCP, role.decoded.BoundGCPServiceAccounts
		default:
			continue
		}
		for _, principal := range bound {
			principal = strings.TrimSpace(principal)
			if principal == "" {
				continue
			}
			if strings.Contains(principal, "*") {
				gaps = append(gaps, bridgeGap(role, "wildcard_bound_principal", SecretsIAMTrustChainStatePartial,
					"Vault cloud auth role binds a wildcard principal; no exact CloudResource bridge", nil))
				continue
			}
			candidates := bridgeCandidates(principalKind, principal, index)
			switch {
			case len(candidates) == 0:
				gaps = append(gaps, bridgeGap(role, "missing_bound_principal_resource", SecretsIAMTrustChainStateUnresolved,
					"Vault cloud auth role binds a principal with no collected CloudResource", nil))
				continue
			case len(candidates) > 1:
				evidence := []string{}
				for _, c := range candidates {
					evidence = append(evidence, c.evidence...)
				}
				gaps = append(gaps, bridgeGap(role, "ambiguous_bound_principal_resource", SecretsIAMTrustChainStatePartial,
					"Vault cloud auth role principal resolves to more than one CloudResource", evidence))
				continue
			}
			bridge := secretsIAMVaultCloudBridge(role, principalKind, method, candidates[0])
			if seen[bridge.BridgeID] {
				continue
			}
			seen[bridge.BridgeID] = true
			bridges = append(bridges, bridge)
			bridgePaths, pathGaps := secretsIAMVaultPaths(SecretsIAMIdentityTrustChain{
				ChainID:         bridge.BridgeID,
				EvidenceFactIDs: bridge.EvidenceFactIDs,
			}, role, index)
			paths = append(paths, bridgePaths...)
			gaps = append(gaps, pathGaps...)
		}
	}
	return bridges, paths, gaps
}

func secretsIAMVaultCloudBridge(
	role secretsIAMVaultRole,
	principalKind string,
	authMethod string,
	candidate bridgeCandidate,
) SecretsIAMVaultCloudBridge {
	return SecretsIAMVaultCloudBridge{
		BridgeID:            secretsIAMID("vault_cloud_bridge", role.decoded.RoleJoinKey, candidate.uid),
		State:               SecretsIAMTrustChainStateExact,
		Confidence:          "exact",
		VaultRoleJoinKey:    role.decoded.RoleJoinKey,
		VaultMountJoinKey:   stringOrEmpty(role.decoded.MountJoinKey),
		VaultPolicyJoinKeys: role.decoded.TokenPolicyJoinKeys,
		CloudResourceUID:    candidate.uid,
		PrincipalKind:       principalKind,
		AuthMethod:          authMethod,
		MatchBasis:          secretsIAMBridgeMatchExactBoundPrincipal,
		EvidenceFactIDs:     payloadcore.UniqueSortedStrings(append([]string{role.env.FactID}, candidate.evidence...)),
		SourceScopes:        payloadcore.UniqueSortedStrings(append([]string{role.env.ScopeID}, candidate.scopes...)),
		SourceGenerations:   payloadcore.UniqueSortedStrings(append([]string{role.env.GenerationID}, candidate.gens...)),
	}
}

// bridgeCandidates returns the distinct CloudResource uids one bound principal
// resolves to. AWS principals resolve through the aws_iam_principal fact for
// the exact ARN (role or user, using the scan boundary's account and region).
// GCP service accounts resolve through gcp_iam_trust_policy facts the
// collector built from the ServiceAccount asset itself: they carry the email
// digest and that asset's CloudResource uid.
func bridgeCandidates(principalKind, principal string, index secretsIAMIndex) []bridgeCandidate {
	byUID := map[string]*bridgeCandidate{}
	add := func(uid string, env facts.Envelope) {
		if uid == "" {
			return
		}
		c := byUID[uid]
		if c == nil {
			c = &bridgeCandidate{uid: uid}
			byUID[uid] = c
		}
		c.evidence = append(c.evidence, env.FactID)
		c.scopes = append(c.scopes, env.ScopeID)
		c.gens = append(c.gens, env.GenerationID)
	}
	switch principalKind {
	case secretsIAMBridgePrincipalAWS:
		for _, p := range index.iamPrincipals[principal] {
			resourceType := ""
			// The collector emits aws_iam_role/aws_iam_user; the schema doc
			// also names the short role/user tokens. Accept both.
			switch strings.ToLower(strings.TrimSpace(p.decoded.PrincipalType)) {
			case iamRoleCloudResourceType, "role":
				resourceType = iamRoleCloudResourceType
			case awsIAMUserCloudResourceType, "user":
				resourceType = awsIAMUserCloudResourceType
			default:
				continue
			}
			if p.decoded.AccountID == "" || p.decoded.Region == "" {
				continue
			}
			add(payloadcore.CloudResourceUID(p.decoded.AccountID, p.decoded.Region, resourceType, principal), p.env)
		}
	case secretsIAMBridgePrincipalGCP:
		for _, trust := range index.gcpTrusts[GCPServiceAccountEmailDigest(principal)] {
			add(strings.TrimSpace(payloadcore.PayloadString(trust.Payload, "target_service_account_cloud_resource_uid")), trust)
		}
	}
	uids := make([]string, 0, len(byUID))
	for uid := range byUID {
		uids = append(uids, uid)
	}
	sort.Strings(uids)
	out := make([]bridgeCandidate, 0, len(uids))
	for _, uid := range uids {
		out = append(out, *byUID[uid])
	}
	return out
}

func bridgeGap(role secretsIAMVaultRole, gapType string, state SecretsIAMTrustChainState, reason string, evidence []string) SecretsIAMPostureGap {
	all := payloadcore.UniqueSortedStrings(append([]string{role.env.FactID}, evidence...))
	return secretsIAMGap(gapType, state, reason, "", all, []string{"cloud_resource"}, nil)
}

// gcpServiceAccountEmailDigest reproduces the collector's redaction-safe GCP
// service-account email digest (lower-cased, trimmed) so a Vault GCP auth
// role's bound email joins the trust-policy facts keyed by that digest.
func GCPServiceAccountEmailDigest(email string) string {
	normalized := strings.ToLower(strings.TrimSpace(email))
	if normalized == "" {
		return ""
	}
	return "sha256:" + facts.StableID("SecretsIAMGCPServiceAccountEmail", map[string]any{"email": normalized})
}
