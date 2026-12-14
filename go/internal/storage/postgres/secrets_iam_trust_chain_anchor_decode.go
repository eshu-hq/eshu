// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"errors"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
	"github.com/eshu-hq/eshu/go/internal/reducer/secretsiam"
)

// postgresFactDecodeError wraps a classified factschema decode failure for
// storage loaders that feed reducer work. It keeps malformed payloads terminal
// and operator-visible instead of retrying or harvesting zero-value anchors.
type postgresFactDecodeError struct {
	factKind string
	err      *factschema.DecodeError
}

func (e *postgresFactDecodeError) Error() string {
	return fmt.Sprintf("decode %s payload: %s", e.factKind, e.err.Error())
}

func (e *postgresFactDecodeError) Unwrap() error {
	return e.err
}

func (e *postgresFactDecodeError) Retryable() bool {
	return false
}

func (e *postgresFactDecodeError) FailureClass() string {
	return e.err.Classification
}

// newPostgresFactDecodeError preserves factschema classification metadata for
// storage-loader errors that flow into reducer queue failure handling.
func newPostgresFactDecodeError(factKind string, err error) *postgresFactDecodeError {
	var decodeErr *factschema.DecodeError
	if errors.As(err, &decodeErr) {
		return &postgresFactDecodeError{factKind: factKind, err: decodeErr}
	}
	return &postgresFactDecodeError{
		factKind: factKind,
		err: &factschema.DecodeError{
			FactKind:       factKind,
			Classification: factschema.ClassificationInputInvalid,
			Err:            err,
		},
	}
}

// postgresFactschemaEnvelope adapts the internal fact envelope to the SDK
// decoder input while treating persisted "0.0.0" as a versionless v1 payload.
func postgresFactschemaEnvelope(env facts.Envelope) factschema.Envelope {
	schemaVersion := env.SchemaVersion
	if schemaVersion == "" || schemaVersion == postgresPersistedVersionlessSchemaVersion {
		schemaVersion = postgresDefaultSchemaMajorVersion
	}
	return factschema.Envelope{
		FactKind:      env.FactKind,
		SchemaVersion: schemaVersion,
		Payload:       env.Payload,
	}
}

const (
	postgresDefaultSchemaMajorVersion         = "1.0.0"
	postgresPersistedVersionlessSchemaVersion = "0.0.0"
)

// secretsIAMTrustChainAnchorOnlyFactKinds lists the kinds the anchor
// extractor below consumes that the trust-chain build does not: they
// contribute role-ARN or service-account anchors for cross-scope
// expansion even though BuildSecretsIAMTrustChainReadModels never indexes
// them. The expansion kind list is the union of this slice and
// secretsiam.SecretsIAMTrustChainBuildFactKinds (#12614);
// TestSecretsIAMTrustChainExpansionKindsMatchConsumers probes addEnvelope
// per kind, so a new anchor case without a matching entry here fails.
var secretsIAMTrustChainAnchorOnlyFactKinds = []string{
	factsidentity.AWSIAMPermissionPolicyFactKind,
	factsidentity.AWSIAMPolicyAttachmentFactKind,
	factsidentity.AWSIAMPermissionBoundaryFactKind,
	factsidentity.KubernetesServiceAccountTokenPostureFactKind,
}

// addEnvelope decodes one secrets/IAM fact through factschema only when that
// fact kind can contribute a join anchor used by the trust-chain SQL predicate.
func (a *secretsIAMTrustChainAnchors) addEnvelope(env facts.Envelope) error {
	schemaEnv := postgresFactschemaEnvelope(env)
	switch env.FactKind {
	case factsidentity.AWSIAMPrincipalFactKind,
		factsidentity.AWSIAMTrustPolicyFactKind,
		factsidentity.AWSIAMPermissionPolicyFactKind,
		factsidentity.AWSIAMPolicyAttachmentFactKind,
		factsidentity.AWSIAMPermissionBoundaryFactKind:
		return a.addAWSEnvelope(schemaEnv, env.FactKind)
	case factsidentity.GCPIAMPrincipalFactKind,
		factsidentity.GCPIAMTrustPolicyFactKind,
		factsidentity.GCPIAMPermissionPolicyFactKind:
		return a.addGCPEnvelope(schemaEnv, env.FactKind)
	case factsidentity.KubernetesServiceAccountFactKind,
		factsidentity.KubernetesWorkloadIdentityUseFactKind,
		factsidentity.KubernetesGCPWorkloadIdentityBindingFactKind,
		factsidentity.KubernetesServiceAccountTokenPostureFactKind,
		factsidentity.EKSIRSAAnnotationFactKind,
		factsidentity.EKSPodIdentityAssociationFactKind:
		return a.addKubernetesEnvelope(schemaEnv, env.FactKind)
	case factsidentity.VaultAuthRoleFactKind,
		factsidentity.VaultACLPolicyFactKind,
		factsidentity.VaultKVMetadataFactKind:
		return a.addVaultEnvelope(schemaEnv, env.FactKind)
	}
	return nil
}

func (a *secretsIAMTrustChainAnchors) addAWSEnvelope(
	schemaEnv factschema.Envelope,
	factKind string,
) error {
	switch factKind {
	case factsidentity.AWSIAMPrincipalFactKind:
		principal, err := factschema.DecodeAWSIAMPrincipal(schemaEnv)
		if err != nil {
			return newPostgresFactDecodeError(factschema.FactKindAWSIAMPrincipal, err)
		}
		a.roleARNs.add(principal.PrincipalARN)
	case factsidentity.AWSIAMTrustPolicyFactKind:
		policy, err := factschema.DecodeAWSIAMTrustPolicy(schemaEnv)
		if err != nil {
			return newPostgresFactDecodeError(factschema.FactKindAWSIAMTrustPolicy, err)
		}
		a.roleARNs.add(policy.RoleARN)
		a.webIdentitySubjectFingerprints.addAll(policy.WebIdentitySubjectFingerprints)
	case factsidentity.AWSIAMPermissionPolicyFactKind:
		policy, err := factschema.DecodeAWSIAMPermissionPolicy(schemaEnv)
		if err != nil {
			return newPostgresFactDecodeError(factschema.FactKindAWSIAMPermissionPolicy, err)
		}
		a.roleARNs.add(policy.PrincipalARN)
	case factsidentity.AWSIAMPolicyAttachmentFactKind:
		attachment, err := factschema.DecodeAWSIAMPolicyAttachment(schemaEnv)
		if err != nil {
			return newPostgresFactDecodeError(factschema.FactKindAWSIAMPolicyAttachment, err)
		}
		a.roleARNs.add(attachment.PrincipalARN)
	case factsidentity.AWSIAMPermissionBoundaryFactKind:
		boundary, err := factschema.DecodeAWSIAMPermissionBoundary(schemaEnv)
		if err != nil {
			return newPostgresFactDecodeError(factschema.FactKindAWSIAMPermissionBoundary, err)
		}
		a.roleARNs.add(boundary.PrincipalARN)
	}
	return nil
}

func (a *secretsIAMTrustChainAnchors) addGCPEnvelope(
	schemaEnv factschema.Envelope,
	factKind string,
) error {
	switch factKind {
	case factsidentity.GCPIAMPrincipalFactKind:
		principal, err := factschema.DecodeGCPIAMPrincipal(schemaEnv)
		if err != nil {
			return newPostgresFactDecodeError(factschema.FactKindGCPIAMPrincipal, err)
		}
		a.gcpPrincipalFingerprints.add(principal.PrincipalFingerprint)
	case factsidentity.GCPIAMTrustPolicyFactKind:
		policy, err := factschema.DecodeGCPIAMTrustPolicy(schemaEnv)
		if err != nil {
			return newPostgresFactDecodeError(factschema.FactKindGCPIAMTrustPolicy, err)
		}
		a.gcpPrincipalFingerprints.add(policy.TargetPrincipalFingerprint)
		a.gcpServiceAccountEmailDigests.add(policy.TargetServiceAccountEmailDigest)
		a.webIdentitySubjectFingerprints.add(stringPtrValue(policy.GCPWorkloadIdentitySubjectFingerprint))
	case factsidentity.GCPIAMPermissionPolicyFactKind:
		policy, err := factschema.DecodeGCPIAMPermissionPolicy(schemaEnv)
		if err != nil {
			return newPostgresFactDecodeError(factschema.FactKindGCPIAMPermissionPolicy, err)
		}
		a.gcpPrincipalFingerprints.add(policy.PrincipalFingerprint)
	}
	return nil
}

func (a *secretsIAMTrustChainAnchors) addKubernetesEnvelope(
	schemaEnv factschema.Envelope,
	factKind string,
) error {
	switch factKind {
	case factsidentity.KubernetesServiceAccountFactKind:
		account, err := factschema.DecodeKubernetesServiceAccount(schemaEnv)
		if err != nil {
			return newPostgresFactDecodeError(factschema.FactKindKubernetesServiceAccount, err)
		}
		a.serviceAccountJoinKeys.add(account.ServiceAccountJoinKey)
	case factsidentity.KubernetesWorkloadIdentityUseFactKind:
		use, err := factschema.DecodeKubernetesWorkloadIdentityUse(schemaEnv)
		if err != nil {
			return newPostgresFactDecodeError(factschema.FactKindKubernetesWorkloadIdentityUse, err)
		}
		a.serviceAccountJoinKeys.add(use.ServiceAccountJoinKey)
	case factsidentity.KubernetesGCPWorkloadIdentityBindingFactKind:
		binding, err := factschema.DecodeKubernetesGCPWorkloadIdentityBinding(schemaEnv)
		if err != nil {
			return newPostgresFactDecodeError(factschema.FactKindKubernetesGCPWorkloadIdentityBinding, err)
		}
		a.serviceAccountJoinKeys.add(binding.ServiceAccountJoinKey)
		a.gcpServiceAccountEmailDigests.add(binding.GCPServiceAccountEmailDigest)
		a.webIdentitySubjectFingerprints.add(binding.GCPWorkloadIdentitySubjectFingerprint)
	case factsidentity.KubernetesServiceAccountTokenPostureFactKind:
		posture, err := factschema.DecodeKubernetesServiceAccountTokenPosture(schemaEnv)
		if err != nil {
			return newPostgresFactDecodeError(factschema.FactKindKubernetesServiceAccountTokenPosture, err)
		}
		a.serviceAccountJoinKeys.add(posture.ServiceAccountJoinKey)
	case factsidentity.EKSIRSAAnnotationFactKind:
		annotation, err := factschema.DecodeEKSIRSAAnnotation(schemaEnv)
		if err != nil {
			return newPostgresFactDecodeError(factschema.FactKindEKSIRSAAnnotation, err)
		}
		a.serviceAccountJoinKeys.add(annotation.ServiceAccountJoinKey)
		a.roleARNs.add(annotation.RoleARN)
		a.webIdentitySubjectFingerprints.add(stringPtrValue(annotation.WebIdentitySubjectFingerprint))
	case factsidentity.EKSPodIdentityAssociationFactKind:
		association, err := factschema.DecodeEKSPodIdentityAssociation(schemaEnv)
		if err != nil {
			return newPostgresFactDecodeError(factschema.FactKindEKSPodIdentityAssociation, err)
		}
		a.serviceAccountJoinKeys.add(association.ServiceAccountJoinKey)
		a.roleARNs.add(association.RoleARN)
	}
	return nil
}

func (a *secretsIAMTrustChainAnchors) addVaultEnvelope(
	schemaEnv factschema.Envelope,
	factKind string,
) error {
	switch factKind {
	case factsidentity.VaultAuthRoleFactKind:
		role, err := factschema.DecodeVaultAuthRole(schemaEnv)
		if err != nil {
			return newPostgresFactDecodeError(factschema.FactKindVaultAuthRole, err)
		}
		a.serviceAccountJoinKeys.addAll(role.BoundServiceAccountJoinKeys)
		a.vaultPolicyJoinKeys.addAll(role.TokenPolicyJoinKeys)
		// Vault AWS/GCP auth roles bridge to the exact cloud principal they
		// bind (#12263): expand to that ARN's aws_iam_principal and that
		// email's gcp_iam_trust_policy. Wildcards never bridge, so they add
		// no anchor.
		for _, arn := range role.BoundAWSARNs {
			if !strings.Contains(arn, "*") {
				a.roleARNs.add(arn)
			}
		}
		for _, email := range role.BoundGCPServiceAccounts {
			if !strings.Contains(email, "*") {
				a.gcpServiceAccountEmailDigests.add(secretsiam.GCPServiceAccountEmailDigest(email))
			}
		}
	case factsidentity.VaultACLPolicyFactKind:
		policy, err := factschema.DecodeVaultACLPolicy(schemaEnv)
		if err != nil {
			return newPostgresFactDecodeError(factschema.FactKindVaultACLPolicy, err)
		}
		a.vaultPolicyJoinKeys.add(policy.PolicyJoinKey)
		clusterID := strings.TrimSpace(stringPtrValue(policy.VaultClusterID))
		for _, rule := range policy.Rules {
			a.vaultKVPathFingerprints.add(stringPtrValue(rule.PathFingerprint))
			a.vaultKVClusterMounts.addAll(vaultRuleClusterMountAnchors(clusterID, stringPtrValue(rule.Path)))
		}
	case factsidentity.VaultKVMetadataFactKind:
		metadata, err := factschema.DecodeVaultKVMetadata(schemaEnv)
		if err != nil {
			return newPostgresFactDecodeError(factschema.FactKindVaultKVMetadata, err)
		}
		a.vaultKVPathFingerprints.add(metadata.KVPathFingerprint)
	}
	return nil
}

// stringPtrValue returns the pointed string or an empty string for optional
// fields whose absence should not create an anchor.
func stringPtrValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// vaultRuleClusterMountAnchors derives bounded "<cluster>|<mount>" expansion
// anchors from one plaintext Vault ACL policy rule path so KV v2 and glob
// rules (where rule.path_fingerprint hashes the rule path rather than the
// relative secret path) expand to the cluster's matching vault_kv_metadata
// rows across scopes (#12263). A rule with a wildcard in the mount position
// emits "<cluster>|*".
func vaultRuleClusterMountAnchors(clusterID, rulePath string) []string {
	parts := strings.Split(strings.TrimSpace(rulePath), "/")
	segments := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			segments = append(segments, part)
		}
	}
	if len(segments) == 0 {
		return nil
	}
	prefixEnd := len(segments)
	for i, seg := range segments {
		if seg == "data" || seg == "metadata" {
			prefixEnd = i
			break
		}
	}
	if prefixEnd == len(segments) {
		for i, seg := range segments {
			if strings.ContainsAny(seg, "+*") {
				prefixEnd = i
				break
			}
		}
	}
	if prefixEnd == 0 {
		return []string{clusterID + "|*"}
	}
	prefix := segments[:prefixEnd]
	for _, seg := range prefix {
		if strings.ContainsAny(seg, "+*") {
			return []string{clusterID + "|*"}
		}
	}
	// Emit every non-empty suffix of prefix so both multi-segment mounts
	// ("team/kv") and parent-namespace rules ("ns2/secret/data/...") reach
	// the target KV metadata row's mount_path.
	out := make([]string, 0, len(prefix))
	for i := range prefix {
		out = append(out, clusterID+"|"+strings.Join(prefix[i:], "/"))
	}
	return out
}

// shouldKeepExpandedSecretsIAMEnvelope filters out unrelated GCP vault_auth_role
// facts returned by the SQL cardinality($7) > 0 predicate when the role matched
// no service account, policy, AWS ARN, or GCP email digest anchor in frontier
// or queried.
func shouldKeepExpandedSecretsIAMEnvelope(
	env facts.Envelope,
	frontier secretsIAMTrustChainAnchors,
	queried secretsIAMTrustChainAnchors,
) bool {
	if env.FactKind != factsidentity.VaultAuthRoleFactKind || len(frontier.gcpServiceAccountEmailDigests) == 0 {
		return true
	}
	role, err := factschema.DecodeVaultAuthRole(postgresFactschemaEnvelope(env))
	if err != nil {
		return true
	}
	if !strings.EqualFold(strings.TrimSpace(stringPtrValue(role.AuthMethod)), "gcp") {
		return true
	}
	for _, sa := range role.BoundServiceAccountJoinKeys {
		if _, ok := frontier.serviceAccountJoinKeys[strings.TrimSpace(sa)]; ok {
			return true
		}
	}
	for _, pol := range role.TokenPolicyJoinKeys {
		if _, ok := frontier.vaultPolicyJoinKeys[strings.TrimSpace(pol)]; ok {
			return true
		}
	}
	for _, arn := range role.BoundAWSARNs {
		if _, ok := frontier.roleARNs[strings.TrimSpace(arn)]; ok {
			return true
		}
	}
	for _, email := range role.BoundGCPServiceAccounts {
		if strings.Contains(email, "*") {
			continue
		}
		digest := secretsiam.GCPServiceAccountEmailDigest(email)
		if _, ok := frontier.gcpServiceAccountEmailDigests[digest]; ok {
			return true
		}
		if _, ok := queried.gcpServiceAccountEmailDigests[digest]; ok {
			return true
		}
	}
	return false
}
