// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// KubernetesCommon carries the redaction-safe common payload fields shared by
// Kubernetes secrets_iam source facts.
type KubernetesCommon struct {
	ClusterID              string `json:"cluster_id"`
	Provider               string `json:"provider"`
	CollectorInstanceID    string `json:"collector_instance_id"`
	RedactionPolicyVersion string `json:"redaction_policy_version"`
}

// KubernetesRBACRule is the typed nested payload for one redacted RBAC rule
// summary inside a k8s_rbac_role fact.
type KubernetesRBACRule struct {
	Verbs                  []string `json:"verbs,omitempty"`
	APIGroups              []string `json:"api_groups,omitempty"`
	Resources              []string `json:"resources,omitempty"`
	ResourceNameCount      *int     `json:"resource_name_count,omitempty"`
	ResourceNamesPresent   *bool    `json:"resource_names_present,omitempty"`
	NonResourceURLCount    *int     `json:"non_resource_url_count,omitempty"`
	NonResourceURLsPresent *bool    `json:"non_resource_urls_present,omitempty"`
}

// KubernetesRBACSubject is the typed nested payload for one redacted RBAC
// binding subject.
type KubernetesRBACSubject struct {
	Kind                  *string `json:"kind,omitempty"`
	APIGroup              *string `json:"api_group,omitempty"`
	NamespaceFingerprint  *string `json:"namespace_fingerprint,omitempty"`
	NameFingerprint       *string `json:"name_fingerprint,omitempty"`
	ServiceAccountJoinKey *string `json:"service_account_join_key,omitempty"`
}

// KubernetesRBACRole is the schema-version-1 payload for a "k8s_rbac_role"
// source fact.
type KubernetesRBACRole struct {
	ClusterID                  string               `json:"cluster_id"`
	Provider                   string               `json:"provider"`
	CollectorInstanceID        string               `json:"collector_instance_id"`
	RedactionPolicyVersion     string               `json:"redaction_policy_version"`
	RoleKind                   string               `json:"role_kind"`
	RoleScope                  string               `json:"role_scope"`
	RoleJoinKey                string               `json:"role_join_key"`
	NamespaceFingerprint       *string              `json:"namespace_fingerprint,omitempty"`
	RoleNameFingerprint        *string              `json:"role_name_fingerprint,omitempty"`
	UIDFingerprint             *string              `json:"uid_fingerprint,omitempty"`
	ResourceVersionFingerprint *string              `json:"resource_version_fingerprint,omitempty"`
	Rules                      []KubernetesRBACRule `json:"rules,omitempty"`
	RuleCount                  *int                 `json:"rule_count,omitempty"`
}

// KubernetesRBACBinding is the schema-version-1 payload for a
// "k8s_rbac_binding" source fact.
type KubernetesRBACBinding struct {
	ClusterID                  string                  `json:"cluster_id"`
	Provider                   string                  `json:"provider"`
	CollectorInstanceID        string                  `json:"collector_instance_id"`
	RedactionPolicyVersion     string                  `json:"redaction_policy_version"`
	BindingKind                string                  `json:"binding_kind"`
	BindingScope               string                  `json:"binding_scope"`
	RoleRefKind                string                  `json:"role_ref_kind"`
	RoleRefJoinKey             string                  `json:"role_ref_join_key"`
	NamespaceFingerprint       *string                 `json:"namespace_fingerprint,omitempty"`
	BindingNameFingerprint     *string                 `json:"binding_name_fingerprint,omitempty"`
	UIDFingerprint             *string                 `json:"uid_fingerprint,omitempty"`
	ResourceVersionFingerprint *string                 `json:"resource_version_fingerprint,omitempty"`
	RoleRefAPIGroup            *string                 `json:"role_ref_api_group,omitempty"`
	RoleRefNameFingerprint     *string                 `json:"role_ref_name_fingerprint,omitempty"`
	SubjectCount               *int                    `json:"subject_count,omitempty"`
	Subjects                   []KubernetesRBACSubject `json:"subjects,omitempty"`
}

// KubernetesServiceAccountTokenPosture is the schema-version-1 payload for a
// "k8s_service_account_token_posture" source fact.
type KubernetesServiceAccountTokenPosture struct {
	ClusterID                    string  `json:"cluster_id"`
	Provider                     string  `json:"provider"`
	CollectorInstanceID          string  `json:"collector_instance_id"`
	RedactionPolicyVersion       string  `json:"redaction_policy_version"`
	ServiceAccountJoinKey        string  `json:"service_account_join_key"`
	NamespaceFingerprint         *string `json:"namespace_fingerprint,omitempty"`
	ServiceAccountFingerprint    *string `json:"service_account_fingerprint,omitempty"`
	ServiceAccountUIDFingerprint *string `json:"service_account_uid_fingerprint,omitempty"`
	AutomountToken               *string `json:"automount_token,omitempty"`
	SecretRefCount               *int    `json:"secret_ref_count,omitempty"`
	ImagePullSecretRefCount      *int    `json:"image_pull_secret_ref_count,omitempty"`
}

// VaultCommon carries the redaction-safe common payload fields shared by Vault
// secrets_iam source facts.
type VaultCommon struct {
	VaultClusterID         string  `json:"vault_cluster_id"`
	NamespaceFingerprint   *string `json:"namespace_fingerprint,omitempty"`
	Provider               string  `json:"provider"`
	CollectorInstanceID    string  `json:"collector_instance_id"`
	RedactionPolicyVersion string  `json:"redaction_policy_version"`
}

// VaultAuthMount is the schema-version-1 payload for a "vault_auth_mount"
// source fact.
type VaultAuthMount struct {
	VaultClusterID           string  `json:"vault_cluster_id"`
	Provider                 string  `json:"provider"`
	CollectorInstanceID      string  `json:"collector_instance_id"`
	RedactionPolicyVersion   string  `json:"redaction_policy_version"`
	AuthMethod               string  `json:"auth_method"`
	MountJoinKey             string  `json:"mount_join_key"`
	NamespaceFingerprint     *string `json:"namespace_fingerprint,omitempty"`
	MountPathFingerprint     *string `json:"mount_path_fingerprint,omitempty"`
	MountPathDepth           *int    `json:"mount_path_depth,omitempty"`
	MountAccessorFingerprint *string `json:"mount_accessor_fingerprint,omitempty"`
	Local                    *bool   `json:"local,omitempty"`
	DefaultLeaseTTLSeconds   *int    `json:"default_lease_ttl_seconds,omitempty"`
	MaxLeaseTTLSeconds       *int    `json:"max_lease_ttl_seconds,omitempty"`

	// The fields below are optional plaintext structural metadata
	// (eshu-hq/eshu-sdk#111). AuthMethod above already carries the method
	// type.

	// MountPath is the auth mount path (for example "auth/kubernetes/").
	MountPath *string `json:"mount_path,omitempty"`
	// Namespace is the Vault Enterprise namespace path.
	Namespace *string `json:"namespace,omitempty"`
	// Accessor is the mount accessor (for example "auth_kubernetes_1a2b3c4d"),
	// a non-secret identifier that aliases reference.
	Accessor *string `json:"accessor,omitempty"`
	// Description is the operator-written mount description. Producers must
	// not copy secret material into it.
	Description *string `json:"description,omitempty"`
}

// VaultIdentityEntity is the schema-version-1 payload for a
// "vault_identity_entity" source fact.
type VaultIdentityEntity struct {
	VaultClusterID         string  `json:"vault_cluster_id"`
	Provider               string  `json:"provider"`
	CollectorInstanceID    string  `json:"collector_instance_id"`
	RedactionPolicyVersion string  `json:"redaction_policy_version"`
	EntityJoinKey          string  `json:"entity_join_key"`
	NamespaceFingerprint   *string `json:"namespace_fingerprint,omitempty"`
	EntityIDFingerprint    *string `json:"entity_id_fingerprint,omitempty"`
	EntityNameFingerprint  *string `json:"entity_name_fingerprint,omitempty"`
	AliasCount             *int    `json:"alias_count,omitempty"`
	GroupCount             *int    `json:"group_count,omitempty"`
	Disabled               *bool   `json:"disabled,omitempty"`

	// The fields below are optional plaintext structural metadata
	// (eshu-hq/eshu-sdk#111). Entity metadata values are never carried.

	// EntityID is the Vault entity ID (a UUID), the value
	// vault_identity_group.member_entity_ids references.
	EntityID *string `json:"entity_id,omitempty"`
	// EntityName is the entity name. Producers must omit names that are a
	// person's email address.
	EntityName *string `json:"entity_name,omitempty"`
	// Namespace is the Vault Enterprise namespace path.
	Namespace *string `json:"namespace,omitempty"`
	// PolicyNames are the ACL policy names attached directly to the entity.
	PolicyNames []string `json:"policy_names,omitempty"`
	// GroupIDs are the IDs of the identity groups the entity belongs to.
	GroupIDs []string `json:"group_ids,omitempty"`
}

// VaultIdentityAlias is the schema-version-1 payload for a
// "vault_identity_alias" source fact.
type VaultIdentityAlias struct {
	VaultClusterID           string  `json:"vault_cluster_id"`
	Provider                 string  `json:"provider"`
	CollectorInstanceID      string  `json:"collector_instance_id"`
	RedactionPolicyVersion   string  `json:"redaction_policy_version"`
	AliasIDFingerprint       string  `json:"alias_id_fingerprint"`
	EntityJoinKey            string  `json:"entity_join_key"`
	MountJoinKey             string  `json:"mount_join_key"`
	NamespaceFingerprint     *string `json:"namespace_fingerprint,omitempty"`
	AliasNameFingerprint     *string `json:"alias_name_fingerprint,omitempty"`
	MountAccessorFingerprint *string `json:"mount_accessor_fingerprint,omitempty"`

	// The fields below are optional plaintext structural metadata
	// (eshu-hq/eshu-sdk#111).

	// AliasName is the alias name the auth method reports (for example a
	// service-account UID or role name). Producers must omit alias names that
	// are a person's email address or username.
	AliasName *string `json:"alias_name,omitempty"`
	// MountAccessor is the accessor of the auth mount the alias belongs to.
	MountAccessor *string `json:"mount_accessor,omitempty"`
	// MountPath is the path of the auth mount the alias belongs to.
	MountPath *string `json:"mount_path,omitempty"`
	// Namespace is the Vault Enterprise namespace path.
	Namespace *string `json:"namespace,omitempty"`
}

// VaultSecretEngineMount is the schema-version-1 payload for a
// "vault_secret_engine_mount" source fact.
type VaultSecretEngineMount struct {
	VaultClusterID           string  `json:"vault_cluster_id"`
	Provider                 string  `json:"provider"`
	CollectorInstanceID      string  `json:"collector_instance_id"`
	RedactionPolicyVersion   string  `json:"redaction_policy_version"`
	MountJoinKey             string  `json:"mount_join_key"`
	MountType                string  `json:"mount_type"`
	NamespaceFingerprint     *string `json:"namespace_fingerprint,omitempty"`
	MountPathFingerprint     *string `json:"mount_path_fingerprint,omitempty"`
	MountPathDepth           *int    `json:"mount_path_depth,omitempty"`
	MountAccessorFingerprint *string `json:"mount_accessor_fingerprint,omitempty"`
	KVVersion                *string `json:"kv_version,omitempty"`
	Local                    *bool   `json:"local,omitempty"`
	DefaultLeaseTTLSeconds   *int    `json:"default_lease_ttl_seconds,omitempty"`
	MaxLeaseTTLSeconds       *int    `json:"max_lease_ttl_seconds,omitempty"`

	// The fields below are optional plaintext engine configuration metadata
	// (eshu-hq/eshu-sdk#111). No key material, certificate, or connection
	// string is ever carried.

	// MountPath is the secrets engine mount path (for example "pki/").
	MountPath *string `json:"mount_path,omitempty"`
	// EngineType is the engine plugin type (for example "kv", "pki",
	// "transit", "database"). Producers set it to the same value as MountType.
	EngineType *string `json:"engine_type,omitempty"`
	// EngineVersion is the running plugin version the mount reports.
	EngineVersion *string `json:"engine_version,omitempty"`
	// Namespace is the Vault Enterprise namespace path.
	Namespace *string `json:"namespace,omitempty"`
	// Accessor is the mount accessor, a non-secret identifier.
	Accessor *string `json:"accessor,omitempty"`
	// Description is the operator-written mount description. Producers must
	// not copy secret material into it.
	Description *string `json:"description,omitempty"`
	// ConfiguredRoles are the role or key NAMES configured on the engine (PKI
	// roles, Transit key names, database roles). Names only: never keys,
	// certificates, or passwords.
	ConfiguredRoles []string `json:"configured_roles,omitempty"`
}

// CoverageWarning is the schema-version-1 payload for a
// "secrets_iam_coverage_warning" source fact.
type CoverageWarning struct {
	Provider                 string         `json:"provider"`
	CollectorInstanceID      string         `json:"collector_instance_id"`
	RedactionPolicyVersion   string         `json:"redaction_policy_version"`
	WarningKind              string         `json:"warning_kind"`
	SourceState              string         `json:"source_state"`
	AccountID                *string        `json:"account_id,omitempty"`
	Region                   *string        `json:"region,omitempty"`
	ClusterID                *string        `json:"cluster_id,omitempty"`
	VaultClusterID           *string        `json:"vault_cluster_id,omitempty"`
	NamespaceFingerprint     *string        `json:"namespace_fingerprint,omitempty"`
	ResourceScope            *string        `json:"resource_scope,omitempty"`
	ErrorClass               *string        `json:"error_class,omitempty"`
	Message                  *string        `json:"message,omitempty"`
	Attributes               map[string]any `json:"attributes,omitempty"`
	MessagePresent           *bool          `json:"message_present,omitempty"`
	MessageFingerprint       *string        `json:"message_fingerprint,omitempty"`
	AttributeCount           *int           `json:"attribute_count,omitempty"`
	AttributeKeyFingerprints []string       `json:"attribute_key_fingerprints,omitempty"`
}
