// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// VaultAuthRole is the schema-version-1 typed payload for the
// "vault_auth_role" fact kind: one Vault Kubernetes (or other) auth role,
// carrying the bound service-account selector and token policy references as
// redaction-safe join keys.
//
// RoleJoinKey is required: the collector emitter
// (secretsiam.NewVaultAuthRoleEnvelope) always derives it from MountPath and
// RoleName and it is the reducer's sole index key
// (index.vaultRoles/vaultAuthRoles in buildSecretsIAMIndex). A payload
// missing this key could never join to a service account or resolve any
// vault-role identity in a trust chain, so it dead-letters as input_invalid
// rather than silently vanishing from the index the way the pre-typing
// addByKey blank-key guard did.
//
// BoundServiceAccountJoinKeys is optional: the emitter omits the payload key
// entirely when it resolves zero bound service-account join keys
// (`if len(serviceAccountJoinKeys) > 0`), so an absent value is a valid "no
// resolvable bound service account" observation, not a decode failure. The
// reducer's read side already tolerates this (payloadStrings returns an empty
// slice for an absent key); this struct preserves that tolerance.
type VaultAuthRole struct {
	// RoleJoinKey is the collector-derived stable join key for this auth
	// role (mount + role name fingerprint). Required -- the reducer's sole
	// index key for a Vault auth role.
	RoleJoinKey string `json:"role_join_key"`

	// MountJoinKey is the collector-derived stable join key for the auth
	// mount this role belongs to. Optional: always emitted by the collector,
	// but not itself a reducer join anchor the way RoleJoinKey is.
	MountJoinKey *string `json:"mount_join_key,omitempty"`

	// BoundServiceAccountJoinKeys lists the service-account join keys this
	// role's Kubernetes auth-method selector resolves to. Optional: absent
	// when the collector resolves zero bound service accounts (a wildcard
	// selector or an unresolvable binding), matching
	// BoundServiceAccountSelectorWildcard's own semantics.
	BoundServiceAccountJoinKeys []string `json:"bound_service_account_join_keys,omitempty"`

	// BoundServiceAccountSelectorWildcard reports whether the role's bound
	// service-account or bound-namespace selector contains a wildcard.
	// Optional: the collector always emits this key, but it is modeled as
	// optional so an older payload lacking it still decodes (defaults to
	// false / "not a wildcard" on the reducer's read side, matching
	// payloadBool's pre-typing zero-value behavior).
	BoundServiceAccountSelectorWildcard *bool `json:"bound_service_account_selector_wildcard,omitempty"`

	// TokenPolicyJoinKeys lists the join keys for the Vault ACL policies this
	// role's issued tokens carry. Optional: the collector always emits this
	// key (even as an empty slice when the role has zero token policies), so
	// an absent value and an empty slice both mean "no token policies."
	TokenPolicyJoinKeys []string `json:"token_policy_join_keys,omitempty"`

	// The fields below are optional plaintext structural metadata
	// (eshu-hq/eshu-sdk#111). They name mounts, roles, policies, and binding
	// selectors; none of them carries a secret ID, an AppRole role ID, a
	// token, a lease, or any other value that could authenticate. A producer
	// that emits only the join keys above keeps decoding unchanged.

	// MountPath is the auth mount path (for example "auth/kubernetes/").
	MountPath *string `json:"mount_path,omitempty"`

	// RoleName is the auth role name.
	RoleName *string `json:"role_name,omitempty"`

	// AuthMethod is the auth method type (for example "kubernetes", "jwt",
	// "aws", "gcp", "approle").
	AuthMethod *string `json:"auth_method,omitempty"`

	// Namespace is the Vault Enterprise namespace path. Empty or absent means
	// the root namespace.
	Namespace *string `json:"namespace,omitempty"`

	// VaultClusterID identifies the Vault cluster the role was read from.
	VaultClusterID *string `json:"vault_cluster_id,omitempty"`

	// PolicyNames are the ACL policy names attached to tokens this role
	// issues, in the same order as TokenPolicyJoinKeys.
	PolicyNames []string `json:"policy_names,omitempty"`

	// BoundServiceAccounts are the Kubernetes service-account names the role
	// binds (bound_service_account_names). May contain "*".
	BoundServiceAccounts []string `json:"bound_service_accounts,omitempty"`

	// BoundNamespaces are the Kubernetes namespaces the role binds
	// (bound_service_account_namespaces). May contain "*".
	BoundNamespaces []string `json:"bound_namespaces,omitempty"`

	// BoundAWSARNs are the IAM principal or role ARNs an AWS auth role binds.
	BoundAWSARNs []string `json:"bound_aws_arns,omitempty"`

	// BoundGCPServiceAccounts are the GCP service-account emails a GCP auth
	// role binds. These are workload identities, not personal addresses.
	BoundGCPServiceAccounts []string `json:"bound_gcp_service_accounts,omitempty"`

	// BoundAudiences are the audiences a JWT/OIDC or Kubernetes role accepts.
	BoundAudiences []string `json:"bound_audiences,omitempty"`

	// BoundClaimsKeys are the claim NAMES a JWT/OIDC role's bound_claims
	// constrains. Claim values are never carried.
	BoundClaimsKeys []string `json:"bound_claims_keys,omitempty"`

	// AliasNameSource is the Kubernetes auth alias_name_source setting (for
	// example "serviceaccount_uid" or "serviceaccount_name").
	AliasNameSource *string `json:"alias_name_source,omitempty"`
}

// VaultACLPolicyRule is the schema-version-1 typed payload for one rule
// entry inside a vault_acl_policy fact's "rules" array. It is a fully typed
// nested struct, not a map[string]any pass-through: the collector emitter
// (secretsiam.vaultPolicyRulePayloads) always emits exactly this
// {path_fingerprint, path_depth, capabilities} shape per rule.
type VaultACLPolicyRule struct {
	// PathFingerprint is the redaction-safe fingerprint of the Vault path
	// this rule governs. Optional: the collector always emits a
	// fingerprint, but the field stays a pointer so an absent or malformed
	// rule entry in a heterogeneous historical payload does not force a
	// decode failure for the OTHER rules in the same array (the reducer's
	// secret-access-path resolution simply skips a rule whose
	// PathFingerprint does not join to any vault_kv_metadata fact, its
	// existing tolerant behavior).
	PathFingerprint *string `json:"path_fingerprint,omitempty"`

	// PathDepth is the Vault path's segment depth. Optional: emitted by the
	// collector but not read by any reducer trust-chain logic today.
	PathDepth *int `json:"path_depth,omitempty"`

	// Capabilities lists the Vault ACL capabilities this rule grants (for
	// example "read", "list"). Optional: the collector always emits a
	// (possibly empty) slice.
	Capabilities []string `json:"capabilities,omitempty"`

	// Path is the plaintext Vault policy path pattern this rule governs (for
	// example "secret/data/app/*"). Optional and additive
	// (eshu-hq/eshu-sdk#111): a path pattern is structural metadata, never a
	// secret value. PathFingerprint stays the join anchor to
	// vault_kv_metadata.
	Path *string `json:"path,omitempty"`

	// DeniedParametersPresent reports whether the rule declares any
	// denied_parameters. Optional; the parameter values are never carried.
	DeniedParametersPresent *bool `json:"denied_parameters_present,omitempty"`

	// AllowedParametersKeys are the parameter NAMES the rule's
	// allowed_parameters block lists. Optional; allowed values are never
	// carried.
	AllowedParametersKeys []string `json:"allowed_parameters_keys,omitempty"`
}

// VaultACLPolicy is the schema-version-1 typed payload for the
// "vault_acl_policy" fact kind: one Vault ACL policy's redacted rule summary,
// without the raw policy body.
//
// PolicyJoinKey is required: the collector emitter
// (secretsiam.NewVaultACLPolicyEnvelope) always derives it from PolicyName
// and it is the reducer's sole index key (index.vaultPolicies in
// buildSecretsIAMIndex, joined from VaultAuthRole.TokenPolicyJoinKeys). A
// payload missing this key could never join back to any auth role's token
// policy reference.
type VaultACLPolicy struct {
	// PolicyJoinKey is the collector-derived stable join key for this ACL
	// policy. Required -- the reducer's sole index key for a Vault ACL
	// policy.
	PolicyJoinKey string `json:"policy_join_key"`

	// Rules lists this policy's redacted rule summaries. Optional: the
	// collector always emits a (possibly empty) slice
	// (secretsiam.vaultPolicyRulePayloads returns []map[string]any{} for
	// zero rules, never nil), but the field stays omitempty so an absent key
	// on an older payload still decodes to nil rather than a decode
	// failure -- the reducer's vaultPolicyRules already treats a missing
	// "rules" key as zero rules.
	Rules []VaultACLPolicyRule `json:"rules,omitempty"`

	// PolicyName is the plaintext ACL policy name. Optional and additive
	// (eshu-hq/eshu-sdk#111); the raw policy body is never carried.
	PolicyName *string `json:"policy_name,omitempty"`

	// Namespace is the Vault Enterprise namespace path. Optional.
	Namespace *string `json:"namespace,omitempty"`

	// VaultClusterID identifies the Vault cluster the policy was read from.
	// Optional.
	VaultClusterID *string `json:"vault_cluster_id,omitempty"`

	// RuleCount is the number of path rules in the policy. Optional: the
	// collector already emits it, and it can exceed len(Rules) when a
	// producer bounds the rule list.
	RuleCount *int `json:"rule_count,omitempty"`
}

// VaultKVMetadata is the schema-version-1 typed payload for the
// "vault_kv_metadata" fact kind: one Vault KV v2 metadata path. It never
// carries secret data; the optional plaintext path and metadata key names
// added in eshu-hq/eshu-sdk#111 are structural only.
//
// MountJoinKey and KVPathFingerprint are both required: the collector
// emitter (secretsiam.NewVaultKVMetadataEnvelope) always derives both, and
// together they are the reducer's join key back to a VaultACLPolicyRule's
// PathFingerprint (index.vaultKV in buildSecretsIAMIndex, keyed solely by
// KVPathFingerprint). A payload missing either could never join to the
// secret-access-path resolution the way a real collector-emitted fact always
// can.
type VaultKVMetadata struct {
	// MountJoinKey is the collector-derived stable join key for the KV v2
	// mount this metadata path belongs to. Required -- always emitted by the
	// collector.
	MountJoinKey string `json:"mount_join_key"`

	// KVPathFingerprint is the redaction-safe fingerprint of the KV path.
	// Required -- the reducer's sole index key for a Vault KV metadata
	// fact (index.vaultKV), joined from a VaultACLPolicyRule's
	// PathFingerprint.
	KVPathFingerprint string `json:"kv_path_fingerprint"`

	// PathDepth is the KV path's segment depth. Optional: emitted by the
	// collector but not read by any reducer trust-chain logic today.
	PathDepth *int `json:"path_depth,omitempty"`

	// The fields below are optional plaintext KV v2 metadata
	// (eshu-hq/eshu-sdk#111). They describe where a secret lives and how it
	// is versioned; secret data, data keys, and custom metadata values are
	// never carried.

	// MountPath is the KV v2 mount path (for example "secret/").
	MountPath *string `json:"mount_path,omitempty"`

	// KVPath is the plaintext secret path under the mount (for example
	// "app/api"), with no data.
	KVPath *string `json:"kv_path,omitempty"`

	// Namespace is the Vault Enterprise namespace path.
	Namespace *string `json:"namespace,omitempty"`

	// VaultClusterID identifies the Vault cluster the metadata was read from.
	VaultClusterID *string `json:"vault_cluster_id,omitempty"`

	// CurrentVersion is the current secret version number.
	CurrentVersion *int64 `json:"current_version,omitempty"`

	// MaxVersions is the configured max_versions setting.
	MaxVersions *int64 `json:"max_versions,omitempty"`

	// CASRequired reports the cas_required setting.
	CASRequired *bool `json:"cas_required,omitempty"`

	// CustomMetadataKeys are the custom_metadata key NAMES. Values are never
	// carried.
	CustomMetadataKeys []string `json:"custom_metadata_keys,omitempty"`
}
