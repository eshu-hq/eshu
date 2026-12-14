// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	secretsiamv1 "github.com/eshu-hq/eshu/sdk/go/factschema/secretsiam/v1"
)

// DecodeVaultAuthRole decodes env.Payload into the latest
// secretsiamv1.VaultAuthRole struct for the "vault_auth_role" fact kind,
// dispatching on env.SchemaVersion major per Contract System v1 §3.2.
// Callers (reducer handlers) receive either the decoded struct or a
// classified *DecodeError; they must never substitute a zero-value struct on
// error.
func DecodeVaultAuthRole(env Envelope) (secretsiamv1.VaultAuthRole, error) {
	return decodeLatestMajor[secretsiamv1.VaultAuthRole](FactKindVaultAuthRole, env)
}

// EncodeVaultAuthRole marshals a secretsiamv1.VaultAuthRole into the
// map[string]any payload shape an Envelope carries. It is the inverse of
// DecodeVaultAuthRole for schema-version-1 payloads, used by collectors
// emitting this fact kind and by this module's round-trip tests.
func EncodeVaultAuthRole(role secretsiamv1.VaultAuthRole) (map[string]any, error) {
	payload := map[string]any{"role_join_key": role.RoleJoinKey}
	addStringPtr(payload, "mount_join_key", role.MountJoinKey)
	addStringSlice(payload, "bound_service_account_join_keys", role.BoundServiceAccountJoinKeys)
	addBoolPtr(payload, "bound_service_account_selector_wildcard", role.BoundServiceAccountSelectorWildcard)
	addStringSlice(payload, "token_policy_join_keys", role.TokenPolicyJoinKeys)
	addStringPtr(payload, "mount_path", role.MountPath)
	addStringPtr(payload, "role_name", role.RoleName)
	addStringPtr(payload, "auth_method", role.AuthMethod)
	addStringPtr(payload, "namespace", role.Namespace)
	addStringPtr(payload, "vault_cluster_id", role.VaultClusterID)
	addStringSlice(payload, "policy_names", role.PolicyNames)
	addStringSlice(payload, "bound_service_accounts", role.BoundServiceAccounts)
	addStringSlice(payload, "bound_namespaces", role.BoundNamespaces)
	addStringSlice(payload, "bound_aws_arns", role.BoundAWSARNs)
	addStringSlice(payload, "bound_gcp_service_accounts", role.BoundGCPServiceAccounts)
	addStringSlice(payload, "bound_audiences", role.BoundAudiences)
	addStringSlice(payload, "bound_claims_keys", role.BoundClaimsKeys)
	addStringPtr(payload, "alias_name_source", role.AliasNameSource)
	return payload, nil
}

// DecodeVaultACLPolicy decodes env.Payload into the latest
// secretsiamv1.VaultACLPolicy struct for the "vault_acl_policy" fact kind.
// See DecodeVaultAuthRole for the dispatch and error contract.
func DecodeVaultACLPolicy(env Envelope) (secretsiamv1.VaultACLPolicy, error) {
	return decodeLatestMajor[secretsiamv1.VaultACLPolicy](FactKindVaultACLPolicy, env)
}

// EncodeVaultACLPolicy marshals a secretsiamv1.VaultACLPolicy into the
// map[string]any payload shape an Envelope carries. It is the inverse of
// DecodeVaultACLPolicy for schema-version-1 payloads.
func EncodeVaultACLPolicy(policy secretsiamv1.VaultACLPolicy) (map[string]any, error) {
	payload := map[string]any{"policy_join_key": policy.PolicyJoinKey}
	if policy.Rules != nil {
		payload["rules"] = encodeVaultACLPolicyRules(policy.Rules)
	}
	addStringPtr(payload, "policy_name", policy.PolicyName)
	addStringPtr(payload, "namespace", policy.Namespace)
	addStringPtr(payload, "vault_cluster_id", policy.VaultClusterID)
	addIntPtr(payload, "rule_count", policy.RuleCount)
	return payload, nil
}

// DecodeVaultKVMetadata decodes env.Payload into the latest
// secretsiamv1.VaultKVMetadata struct for the "vault_kv_metadata" fact kind.
// See DecodeVaultAuthRole for the dispatch and error contract.
func DecodeVaultKVMetadata(env Envelope) (secretsiamv1.VaultKVMetadata, error) {
	return decodeLatestMajor[secretsiamv1.VaultKVMetadata](FactKindVaultKVMetadata, env)
}

// EncodeVaultKVMetadata marshals a secretsiamv1.VaultKVMetadata into the
// map[string]any payload shape an Envelope carries. It is the inverse of
// DecodeVaultKVMetadata for schema-version-1 payloads.
func EncodeVaultKVMetadata(metadata secretsiamv1.VaultKVMetadata) (map[string]any, error) {
	payload := map[string]any{
		"mount_join_key":      metadata.MountJoinKey,
		"kv_path_fingerprint": metadata.KVPathFingerprint,
	}
	addIntPtr(payload, "path_depth", metadata.PathDepth)
	addStringPtr(payload, "mount_path", metadata.MountPath)
	addStringPtr(payload, "kv_path", metadata.KVPath)
	addStringPtr(payload, "namespace", metadata.Namespace)
	addStringPtr(payload, "vault_cluster_id", metadata.VaultClusterID)
	addInt64Ptr(payload, "current_version", metadata.CurrentVersion)
	addInt64Ptr(payload, "max_versions", metadata.MaxVersions)
	addBoolPtr(payload, "cas_required", metadata.CASRequired)
	addStringSlice(payload, "custom_metadata_keys", metadata.CustomMetadataKeys)
	return payload, nil
}

// DecodeKubernetesServiceAccount decodes env.Payload into the latest
// secretsiamv1.KubernetesServiceAccount struct for the "k8s_service_account"
// fact kind. See DecodeVaultAuthRole for the dispatch and error contract.
func DecodeKubernetesServiceAccount(env Envelope) (secretsiamv1.KubernetesServiceAccount, error) {
	return decodeLatestMajor[secretsiamv1.KubernetesServiceAccount](FactKindKubernetesServiceAccount, env)
}

// EncodeKubernetesServiceAccount marshals a
// secretsiamv1.KubernetesServiceAccount into the map[string]any payload shape
// an Envelope carries. It is the inverse of DecodeKubernetesServiceAccount
// for schema-version-1 payloads.
func EncodeKubernetesServiceAccount(account secretsiamv1.KubernetesServiceAccount) (map[string]any, error) {
	return map[string]any{
		"service_account_join_key": account.ServiceAccountJoinKey,
	}, nil
}

// DecodeKubernetesWorkloadIdentityUse decodes env.Payload into the latest
// secretsiamv1.KubernetesWorkloadIdentityUse struct for the
// "k8s_workload_identity_use" fact kind. See DecodeVaultAuthRole for the
// dispatch and error contract.
func DecodeKubernetesWorkloadIdentityUse(env Envelope) (secretsiamv1.KubernetesWorkloadIdentityUse, error) {
	return decodeLatestMajor[secretsiamv1.KubernetesWorkloadIdentityUse](FactKindKubernetesWorkloadIdentityUse, env)
}

// EncodeKubernetesWorkloadIdentityUse marshals a
// secretsiamv1.KubernetesWorkloadIdentityUse into the map[string]any payload
// shape an Envelope carries. It is the inverse of
// DecodeKubernetesWorkloadIdentityUse for schema-version-1 payloads.
func EncodeKubernetesWorkloadIdentityUse(use secretsiamv1.KubernetesWorkloadIdentityUse) (map[string]any, error) {
	payload := map[string]any{"service_account_join_key": use.ServiceAccountJoinKey}
	addStringPtr(payload, "workload_object_id", use.WorkloadObjectID)
	addStringPtr(payload, "workload_kind", use.WorkloadKind)
	return payload, nil
}

// DecodeEKSIRSAAnnotation decodes env.Payload into the latest
// secretsiamv1.EKSIRSAAnnotation struct for the "eks_irsa_annotation" fact
// kind. See DecodeVaultAuthRole for the dispatch and error contract.
func DecodeEKSIRSAAnnotation(env Envelope) (secretsiamv1.EKSIRSAAnnotation, error) {
	return decodeLatestMajor[secretsiamv1.EKSIRSAAnnotation](FactKindEKSIRSAAnnotation, env)
}

// EncodeEKSIRSAAnnotation marshals a secretsiamv1.EKSIRSAAnnotation into the
// map[string]any payload shape an Envelope carries. It is the inverse of
// DecodeEKSIRSAAnnotation for schema-version-1 payloads.
func EncodeEKSIRSAAnnotation(annotation secretsiamv1.EKSIRSAAnnotation) (map[string]any, error) {
	payload := map[string]any{
		"service_account_join_key": annotation.ServiceAccountJoinKey,
		"role_arn":                 annotation.RoleARN,
	}
	addStringPtr(payload, "web_identity_subject_fingerprint", annotation.WebIdentitySubjectFingerprint)
	return payload, nil
}

// DecodeEKSPodIdentityAssociation decodes env.Payload into the latest
// secretsiamv1.EKSPodIdentityAssociation struct for the
// "eks_pod_identity_association" fact kind. See DecodeVaultAuthRole for the
// dispatch and error contract.
func DecodeEKSPodIdentityAssociation(env Envelope) (secretsiamv1.EKSPodIdentityAssociation, error) {
	return decodeLatestMajor[secretsiamv1.EKSPodIdentityAssociation](FactKindEKSPodIdentityAssociation, env)
}

// EncodeEKSPodIdentityAssociation marshals a
// secretsiamv1.EKSPodIdentityAssociation into the map[string]any payload
// shape an Envelope carries. It is the inverse of
// DecodeEKSPodIdentityAssociation for schema-version-1 payloads.
func EncodeEKSPodIdentityAssociation(association secretsiamv1.EKSPodIdentityAssociation) (map[string]any, error) {
	return map[string]any{
		"service_account_join_key": association.ServiceAccountJoinKey,
		"role_arn":                 association.RoleARN,
	}, nil
}

// DecodeKubernetesGCPWorkloadIdentityBinding decodes env.Payload into the
// latest secretsiamv1.KubernetesGCPWorkloadIdentityBinding struct for the
// "k8s_gcp_workload_identity_binding" fact kind. See DecodeVaultAuthRole for
// the dispatch and error contract. This kind is IN SCOPE for Wave 4d (the
// K8S lane): it is the Kubernetes-side annotation joined to the GCP IAM
// trust policy the deferred gcp_iam lane still reads raw.
func DecodeKubernetesGCPWorkloadIdentityBinding(env Envelope) (secretsiamv1.KubernetesGCPWorkloadIdentityBinding, error) {
	return decodeLatestMajor[secretsiamv1.KubernetesGCPWorkloadIdentityBinding](FactKindKubernetesGCPWorkloadIdentityBinding, env)
}

// EncodeKubernetesGCPWorkloadIdentityBinding marshals a
// secretsiamv1.KubernetesGCPWorkloadIdentityBinding into the map[string]any
// payload shape an Envelope carries. It is the inverse of
// DecodeKubernetesGCPWorkloadIdentityBinding for schema-version-1 payloads.
func EncodeKubernetesGCPWorkloadIdentityBinding(binding secretsiamv1.KubernetesGCPWorkloadIdentityBinding) (map[string]any, error) {
	return map[string]any{
		"service_account_join_key":                  binding.ServiceAccountJoinKey,
		"gcp_service_account_email_digest":          binding.GCPServiceAccountEmailDigest,
		"gcp_workload_identity_subject_fingerprint": binding.GCPWorkloadIdentitySubjectFingerprint,
	}, nil
}

// DecodeVaultIdentityGroup decodes env.Payload into the latest
// secretsiamv1.VaultIdentityGroup struct for the "vault_identity_group" fact
// kind. A payload missing group_join_key dead-letters as input_invalid. See
// DecodeVaultAuthRole for the dispatch and error contract.
func DecodeVaultIdentityGroup(env Envelope) (secretsiamv1.VaultIdentityGroup, error) {
	return decodeLatestMajor[secretsiamv1.VaultIdentityGroup](FactKindVaultIdentityGroup, env)
}

// EncodeVaultIdentityGroup marshals a secretsiamv1.VaultIdentityGroup into the
// map[string]any payload shape an Envelope carries. It is the inverse of
// DecodeVaultIdentityGroup for schema-version-1 payloads.
func EncodeVaultIdentityGroup(group secretsiamv1.VaultIdentityGroup) (map[string]any, error) {
	return encodeDirectPayload(group)
}

func encodeVaultACLPolicyRules(rules []secretsiamv1.VaultACLPolicyRule) []map[string]any {
	output := make([]map[string]any, 0, len(rules))
	for _, rule := range rules {
		item := map[string]any{}
		addStringPtr(item, "path_fingerprint", rule.PathFingerprint)
		addIntPtr(item, "path_depth", rule.PathDepth)
		addStringSlice(item, "capabilities", rule.Capabilities)
		addStringPtr(item, "path", rule.Path)
		addBoolPtr(item, "denied_parameters_present", rule.DeniedParametersPresent)
		addStringSlice(item, "allowed_parameters_keys", rule.AllowedParametersKeys)
		output = append(output, item)
	}
	return output
}
