// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package familyodu

import (
	iamv1 "github.com/eshu-hq/eshu-sdk/factschema/iam/v1"
	secretsiamv1 "github.com/eshu-hq/eshu-sdk/factschema/secretsiam/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
)

// appendUsesEndpointObservations appends the endpoint observations the live
// projection's cross-scope readiness gate requires: pod-template facts for
// the producing lanes' workloads and aws_resource facts for the exact AWS
// lanes' IAM roles. See appendAuthEndpointObservations for why the family
// carries its own observations and why lane F's Vault Kubernetes chain
// needs a pod template but no aws_resource.
func appendUsesEndpointObservations(factsForOdu *[]facts.Envelope, oduName, scopeID, generationID string) {
	appendVaultWorkloadPodTemplate(factsForOdu, oduName, scopeID, generationID,
		"eshu-fixture-uses", usesVaultPolicyFamilyWorkloadID("a"), "a", "uses-app-a")
	appendVaultWorkloadPodTemplate(factsForOdu, oduName, scopeID, generationID,
		"eshu-fixture-uses", usesVaultPolicyFamilyWorkloadID("b"), "b", "uses-app-b")
	appendVaultWorkloadPodTemplate(factsForOdu, oduName, scopeID, generationID,
		"eshu-fixture-uses", usesVaultPolicyFamilyWorkloadID("c"), "c", "uses-app-c")
	appendVaultWorkloadPodTemplate(factsForOdu, oduName, scopeID, generationID,
		"eshu-fixture-uses", usesVaultPolicyFamilyWorkloadID("e"), "e", "uses-app-e")
	appendVaultWorkloadPodTemplate(factsForOdu, oduName, scopeID, generationID,
		"eshu-fixture-uses", usesVaultPolicyFamilyWorkloadID("f"), "f", "uses-app-f")
	appendVaultIAMRoleResource(factsForOdu, oduName, scopeID, generationID, usesFamilyRoleARNA, "uses-app-a")
	appendVaultIAMRoleResource(factsForOdu, oduName, scopeID, generationID, usesFamilyRoleARNB, "uses-app-b")
	appendVaultIAMRoleResource(factsForOdu, oduName, scopeID, generationID, usesFamilyRoleARNC, "uses-app-c")
	appendVaultIAMRoleResource(factsForOdu, oduName, scopeID, generationID, usesFamilyRoleARNE, "uses-app-e")
}

// The uses_vault_policy family Odù (#6228 slice A, under the #6181
// direct-materialization umbrella).
//
// A DIRECT-materialization family: the reducer writes it straight to the
// secrets/IAM graph writer through the WriteUsesVaultPolicyEdges port of
// the DomainSecretsIAMGraphProjection handler. The relationship type is
// SECRETS_IAM_USES_VAULT_POLICY, read off
// SecretsIAMUsesVaultPolicyEdgeUpsertCypher's MERGE, never derived from
// the port or family name.
//
// Facts are built as typed secretsiamv1 / iamv1 values and encoded through
// the shared fixture seam, never as hand-built maps (Contract System v1).
// The aws_iam_trust_policy facts use the secretsiamv1.AWSIAMTrustPolicy
// struct with the full source context the schema requires.
//
// Every fact shares one scope generation: the trust-chain handler loads one
// scope generation's source facts, so a fixture spanning scopes would not
// mirror any real intent. The scope is deliberately NOT any scope a sibling
// cassette owns: scopes carry one ACTIVE generation, so driving a second
// generation into an occupied scope supersedes the first family's
// generation (the iam_can_assume lesson).

const (
	// UsesVaultPolicyFamilyOduName is this Odù's catalog name, the ref a
	// materialized_edges:uses_vault_policy coverage row names to resolve
	// through it.
	UsesVaultPolicyFamilyOduName = "odu:ifa-uses-vault-policy-family"

	// usesVaultPolicyFamilyScopeID is the single scope every fact in this
	// Odù belongs to.
	usesVaultPolicyFamilyScopeID = "vault:eshu-fixture-uses-account"

	// usesVaultPolicyFamilyGenerationID is the one scope generation the
	// Odù replays.
	usesVaultPolicyFamilyGenerationID = "gen-ifa-uses-vault-policy-family-1"
)

// The fixture join keys, fingerprints, and ARNs. Two roles carry token
// policies through both identity mechanisms (IRSA web-identity and EKS Pod
// Identity) and produce the three edges; lanes C and E produce no Vault
// edge but resolve direct AWS chains, and the remaining lanes are
// deliberate non-producers proving the chain resolves to nothing where it
// must.
const (
	usesFamilyServiceAccountA = "sha256:sa-uses-app-a"
	usesFamilyServiceAccountB = "sha256:sa-uses-app-b"
	usesFamilyServiceAccountC = "sha256:sa-uses-app-c"
	usesFamilyServiceAccountD = "sha256:sa-uses-app-d"
	usesFamilyServiceAccountE = "sha256:sa-uses-app-e"
	usesFamilyServiceAccountF = "sha256:sa-uses-app-f"

	usesFamilyRoleARNA = "arn:aws:iam::123456789012:role/uses-app-a"
	usesFamilyRoleARNB = "arn:aws:iam::123456789012:role/uses-app-b"
	usesFamilyRoleARNC = "arn:aws:iam::123456789012:role/uses-app-c"
	usesFamilyRoleARND = "arn:aws:iam::123456789012:role/uses-app-d"
	usesFamilyRoleARNE = "arn:aws:iam::123456789012:role/uses-app-e"
	usesFamilyRoleARNF = "arn:aws:iam::123456789012:role/uses-app-f"

	usesFamilySubjectA = "sha256:uses-web-identity-subject-a"
	usesFamilySubjectC = "sha256:uses-web-identity-subject-c"
	usesFamilySubjectD = "sha256:uses-web-identity-subject-d"
	usesFamilySubjectF = "sha256:uses-web-identity-subject-f"

	usesFamilyVaultRole1 = "sha256:uses-vault-role-1"
	usesFamilyVaultRole2 = "sha256:uses-vault-role-2"
	usesFamilyVaultRole3 = "sha256:uses-vault-role-3"
	usesFamilyVaultRole4 = "sha256:uses-vault-role-4"
	usesFamilyVaultRole5 = "sha256:uses-vault-role-5"

	usesFamilyVaultPolicy1 = "sha256:uses-vault-policy-1"
	usesFamilyVaultPolicy2 = "sha256:uses-vault-policy-2"
	usesFamilyVaultPolicy3 = "sha256:uses-vault-policy-3"

	usesFamilyMount = "sha256:uses-vault-mount"
)

// usesVaultPolicyFamilyWorkloadID is the stable workload identifier every
// workload identity-use fact carries, suffixed per lane.
func usesVaultPolicyFamilyWorkloadID(lane string) string {
	return "wl-uses-" + lane
}

// appendUsesVaultPolicyVaultRole appends the Vault auth-role fact. policies
// lists the token policy join keys the role's issued tokens carry: the uses
// edges fan out one per key, so the two exact lanes carry policies
// and every other role carries none.
func appendUsesVaultPolicyVaultRole(factsForOdu *[]facts.Envelope, oduName, scopeID, generationID, roleKey string, bound []string, wildcard bool, policies []string) {
	mount := usesFamilyMount
	*factsForOdu = append(*factsForOdu, newSecretsIAMFixtureEnvelope(
		oduName, factsidentity.VaultAuthRoleFactKind,
		scopeID, generationID, roleKey,
		mustEncodeSecretsIAMFixturePayload(oduName, secretsiamv1.VaultAuthRole{
			RoleJoinKey:                         roleKey,
			MountJoinKey:                        &mount,
			BoundServiceAccountJoinKeys:         bound,
			BoundServiceAccountSelectorWildcard: &wildcard,
			TokenPolicyJoinKeys:                 policies,
		}),
	))
}

// appendUsesWebIdentityTrust appends the aws_iam_trust_policy fact carrying
// the web-identity subject the reducer's exactWebIdentityTrust reads, with
// the full source context the schema requires.
func appendUsesWebIdentityTrust(factsForOdu *[]facts.Envelope, oduName, scopeID, generationID, roleARN, subject, effect string, wildcard bool) {
	*factsForOdu = append(*factsForOdu, newSecretsIAMFixtureEnvelope(
		oduName, factsidentity.AWSIAMTrustPolicyFactKind,
		scopeID, generationID, roleARN+":"+effect,
		mustEncodeSecretsIAMFixturePayload(oduName, secretsiamv1.AWSIAMTrustPolicy{
			AccountID:                      "123456789012",
			Region:                         "us-east-1",
			Provider:                       "aws_iam",
			CollectorInstanceID:            "collector-secrets-iam-fixture",
			RedactionPolicyVersion:         "secrets_iam_posture_v1",
			RoleARN:                        roleARN,
			PolicySource:                   "trust",
			Effect:                         effect,
			Actions:                        []string{"sts:assumerolewithwebidentity"},
			WebIdentitySubjectFingerprints: []string{subject},
			WebIdentitySubjectWildcard:     &wildcard,
		}),
	))
}

// appendUsesPodIdentityTrust appends the Pod Identity trust fact with the
// full source context the schema requires.
func appendUsesPodIdentityTrust(factsForOdu *[]facts.Envelope, oduName, scopeID, generationID, roleARN string) {
	*factsForOdu = append(*factsForOdu, newSecretsIAMFixtureEnvelope(
		oduName, factsidentity.AWSIAMTrustPolicyFactKind,
		scopeID, generationID, roleARN+":pod-identity",
		mustEncodeSecretsIAMFixturePayload(oduName, secretsiamv1.AWSIAMTrustPolicy{
			AccountID:              "123456789012",
			Region:                 "us-east-1",
			Provider:               "aws_iam",
			CollectorInstanceID:    "collector-secrets-iam-fixture",
			RedactionPolicyVersion: "secrets_iam_posture_v1",
			RoleARN:                roleARN,
			PolicySource:           "trust",
			Effect:                 "Allow",
			Actions:                []string{"sts:AssumeRole"},
			AssumePrincipals:       []string{"pods.eks.amazonaws.com"},
		}),
	))
}

// UsesVaultPolicyFamilyOdu builds the cataloged Odù for the
// uses_vault_policy direct-materialization family.
//
// Exported because catalog_seed.go registers it at package-init time and
// materializededges' guard test resolves it by name. It panics on an encode
// failure for the same reason IAMCanAssumeFamilyOdu does: a failure means
// the payload contract moved under a committed fixture, and every coverage
// claim built on it is already void.
func UsesVaultPolicyFamilyOdu() CatalogOdu {
	const oduName = UsesVaultPolicyFamilyOduName
	const scopeID = usesVaultPolicyFamilyScopeID
	const generationID = usesVaultPolicyFamilyGenerationID
	factsForOdu := make([]facts.Envelope, 0, 44)

	addServiceAccount := func(joinKey string) {
		factsForOdu = append(factsForOdu, newSecretsIAMFixtureEnvelope(
			oduName, factsidentity.KubernetesServiceAccountFactKind,
			scopeID, generationID, joinKey,
			mustEncodeSecretsIAMFixturePayload(oduName, secretsiamv1.KubernetesServiceAccount{
				ServiceAccountJoinKey: joinKey,
			}),
		))
	}
	addWorkloadUse := func(joinKey, lane string) {
		workloadID := usesVaultPolicyFamilyWorkloadID(lane)
		workloadKind := "deployments"
		factsForOdu = append(factsForOdu, newSecretsIAMFixtureEnvelope(
			oduName, factsidentity.KubernetesWorkloadIdentityUseFactKind,
			scopeID, generationID, joinKey,
			mustEncodeSecretsIAMFixturePayload(oduName, secretsiamv1.KubernetesWorkloadIdentityUse{
				ServiceAccountJoinKey: joinKey,
				WorkloadObjectID:      &workloadID,
				WorkloadKind:          &workloadKind,
			}),
		))
	}
	addIRSA := func(joinKey, roleARN, subject string) {
		factsForOdu = append(factsForOdu, newSecretsIAMFixtureEnvelope(
			oduName, factsidentity.EKSIRSAAnnotationFactKind,
			scopeID, generationID, joinKey,
			mustEncodeSecretsIAMFixturePayload(oduName, secretsiamv1.EKSIRSAAnnotation{
				ServiceAccountJoinKey:         joinKey,
				RoleARN:                       roleARN,
				WebIdentitySubjectFingerprint: &subject,
			}),
		))
	}
	addPodIdentity := func(joinKey, roleARN string) {
		factsForOdu = append(factsForOdu, newSecretsIAMFixtureEnvelope(
			oduName, factsidentity.EKSPodIdentityAssociationFactKind,
			scopeID, generationID, joinKey,
			mustEncodeSecretsIAMFixturePayload(oduName, secretsiamv1.EKSPodIdentityAssociation{
				ServiceAccountJoinKey: joinKey,
				RoleARN:               roleARN,
			}),
		))
	}
	addPrincipal := func(roleARN string) {
		provider := "aws_iam"
		factsForOdu = append(factsForOdu, newSecretsIAMFixtureEnvelope(
			oduName, factsidentity.AWSIAMPrincipalFactKind,
			scopeID, generationID, roleARN,
			mustEncodeSecretsIAMFixturePayload(oduName, iamv1.Principal{
				AccountID:     "123456789012",
				Region:        "us-east-1",
				PrincipalARN:  roleARN,
				PrincipalType: "aws_iam_role",
				Provider:      &provider,
			}),
		))
	}
	// Lane A, EDGES: IRSA web-identity exact chain whose role carries two
	// token policies, fanning out to two uses edges.
	addServiceAccount(usesFamilyServiceAccountA)
	addWorkloadUse(usesFamilyServiceAccountA, "a")
	addIRSA(usesFamilyServiceAccountA, usesFamilyRoleARNA, usesFamilySubjectA)
	addPrincipal(usesFamilyRoleARNA)
	appendUsesWebIdentityTrust(&factsForOdu, oduName, scopeID, generationID, usesFamilyRoleARNA, usesFamilySubjectA, "Allow", false)
	appendUsesVaultPolicyVaultRole(&factsForOdu, oduName, scopeID, generationID,
		usesFamilyVaultRole1, []string{usesFamilyServiceAccountA}, false,
		[]string{usesFamilyVaultPolicy1, usesFamilyVaultPolicy2})

	// Lane B, EDGE: EKS Pod Identity exact chain whose role carries one
	// token policy.
	addServiceAccount(usesFamilyServiceAccountB)
	addWorkloadUse(usesFamilyServiceAccountB, "b")
	addPodIdentity(usesFamilyServiceAccountB, usesFamilyRoleARNB)
	addPrincipal(usesFamilyRoleARNB)
	appendUsesPodIdentityTrust(&factsForOdu, oduName, scopeID, generationID, usesFamilyRoleARNB)
	appendUsesVaultPolicyVaultRole(&factsForOdu, oduName, scopeID, generationID,
		usesFamilyVaultRole2, []string{usesFamilyServiceAccountB}, false,
		[]string{usesFamilyVaultPolicy3})

	// Lane C, NO USES_VAULT_POLICY EDGE: full surroundings but no Vault role
	// bound to the service account, so the chain cannot take the Vault hop.
	// The exact IRSA evidence still resolves a direct AWS chain, so the lane
	// produces USES_SERVICE_ACCOUNT and ASSUMES_IAM_ROLE edges and carries
	// endpoint observations.
	addServiceAccount(usesFamilyServiceAccountC)
	addWorkloadUse(usesFamilyServiceAccountC, "c")
	addIRSA(usesFamilyServiceAccountC, usesFamilyRoleARNC, usesFamilySubjectC)
	addPrincipal(usesFamilyRoleARNC)
	appendUsesWebIdentityTrust(&factsForOdu, oduName, scopeID, generationID, usesFamilyRoleARNC, usesFamilySubjectC, "Allow", false)

	// NO EDGE: a Vault role bound to a service account nobody observed
	// never joins any chain.
	appendUsesVaultPolicyVaultRole(&factsForOdu, oduName, scopeID, generationID,
		usesFamilyVaultRole3, []string{"sha256:sa-uses-ghost"}, false, nil)

	// Lane D, NO EDGE: the lane binds no Vault role at all, so neither the
	// AWS chain nor the Vault Kubernetes chain has a Vault hop to take. Its
	// wildcard web-identity subject trust also never matches exactly, so the
	// role's trust cannot anchor an AWS chain.
	addServiceAccount(usesFamilyServiceAccountD)
	addWorkloadUse(usesFamilyServiceAccountD, "d")
	addIRSA(usesFamilyServiceAccountD, usesFamilyRoleARND, usesFamilySubjectD)
	addPrincipal(usesFamilyRoleARND)
	appendUsesWebIdentityTrust(&factsForOdu, oduName, scopeID, generationID, usesFamilyRoleARND, usesFamilySubjectD, "Allow", true)

	// Lane E, NO USES_VAULT_POLICY EDGE: a wildcard Vault
	// bound-service-account selector refuses the exact Vault join, so the role
	// contributes no Vault chain. The exact Pod Identity evidence still
	// resolves a direct AWS chain, so the lane produces USES_SERVICE_ACCOUNT
	// and ASSUMES_IAM_ROLE edges and carries endpoint observations.
	addServiceAccount(usesFamilyServiceAccountE)
	addWorkloadUse(usesFamilyServiceAccountE, "e")
	addPodIdentity(usesFamilyServiceAccountE, usesFamilyRoleARNE)
	addPrincipal(usesFamilyRoleARNE)
	appendUsesPodIdentityTrust(&factsForOdu, oduName, scopeID, generationID, usesFamilyRoleARNE)
	appendUsesVaultPolicyVaultRole(&factsForOdu, oduName, scopeID, generationID,
		usesFamilyVaultRole4, []string{usesFamilyServiceAccountE}, true, nil)

	// Lane F, NO USES_VAULT_POLICY EDGE: the Deny trust statement blocks the AWS
	// chain and the lane's Vault role carries no policy. Its exact Vault
	// Kubernetes binding still produces the AUTHENTICATES_TO_VAULT_ROLE and
	// USES_SERVICE_ACCOUNT edges, because Vault Kubernetes auth does not
	// depend on the AWS trust, so its workload carries a pod template.
	addServiceAccount(usesFamilyServiceAccountF)
	addWorkloadUse(usesFamilyServiceAccountF, "f")
	addIRSA(usesFamilyServiceAccountF, usesFamilyRoleARNF, usesFamilySubjectF)
	addPrincipal(usesFamilyRoleARNF)
	appendUsesWebIdentityTrust(&factsForOdu, oduName, scopeID, generationID, usesFamilyRoleARNF, usesFamilySubjectF, "Deny", false)
	appendUsesVaultPolicyVaultRole(&factsForOdu, oduName, scopeID, generationID,
		usesFamilyVaultRole5, []string{usesFamilyServiceAccountF}, false, nil)

	appendUsesEndpointObservations(&factsForOdu, oduName, scopeID, generationID)

	return CatalogOdu{
		Odu:    Odu{Name: UsesVaultPolicyFamilyOduName, Facts: factsForOdu},
		Detail: "forty-four facts for the direct-materialization uses_vault_policy family: two exact chains with Vault hops across both identity mechanisms (IRSA web-identity and EKS Pod Identity) whose roles carry three token policies producing three edges, two direct AWS chains that take no Vault hop (missing-Vault-hop and wildcard-Vault-selector lanes), the ghost-bound-role, no-Vault-role, and policy-less Vault Kubernetes controls, and nine endpoint observations (pod templates for the producing lanes' workloads and aws_resource facts for the exact AWS lanes' IAM roles, including the direct AWS lanes) so the live projection's endpoint-readiness gate finds the cross-scope endpoints no other scope commits, so the expected set proves both Vault policy use and restraint",
	}
}
