// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// VaultIdentityGroup is the schema-version-1 typed payload for the
// "vault_identity_group" fact kind (schema 1.0.0, eshu-hq/eshu-sdk#111): one
// Vault identity group with its policy and membership structure.
//
// GroupJoinKey is the only required field. It is the collector-derived stable
// join key for the group, the anchor a reducer indexes the group by, so a
// payload without it could never join to an entity or policy and dead-letters
// as input_invalid. Every other field is optional structural metadata.
//
// The struct carries no group metadata values and no credential of any kind.
// Membership is expressed as Vault entity and group IDs (UUIDs), which are
// identifiers, not personal data.
type VaultIdentityGroup struct {
	// GroupJoinKey is the collector-derived stable join key for the group.
	// Required.
	GroupJoinKey string `json:"group_join_key"`

	// GroupID is the Vault group ID (a UUID). Optional.
	GroupID *string `json:"group_id,omitempty"`

	// GroupName is the group name. Optional.
	GroupName *string `json:"group_name,omitempty"`

	// GroupType is the Vault group type: "internal" (membership managed in
	// Vault) or "external" (membership mapped from an auth provider through
	// a group alias). Optional; the value set stays open.
	GroupType *string `json:"group_type,omitempty"`

	// Namespace is the Vault Enterprise namespace path. Optional.
	Namespace *string `json:"namespace,omitempty"`

	// VaultClusterID identifies the Vault cluster the group was read from.
	// Optional.
	VaultClusterID *string `json:"vault_cluster_id,omitempty"`

	// PolicyNames are the ACL policy names attached to the group. Optional.
	PolicyNames []string `json:"policy_names,omitempty"`

	// PolicyJoinKeys are the vault_acl_policy join keys for PolicyNames, in
	// the same order. Optional.
	PolicyJoinKeys []string `json:"policy_join_keys,omitempty"`

	// MemberEntityIDs are the IDs of the entities that are direct members of
	// an internal group. Optional.
	MemberEntityIDs []string `json:"member_entity_ids,omitempty"`

	// MemberGroupIDs are the IDs of the groups that are direct subgroups of
	// an internal group. Optional.
	MemberGroupIDs []string `json:"member_group_ids,omitempty"`

	// AliasName is the external group alias name (the provider-side group
	// name an external group maps). Optional.
	AliasName *string `json:"alias_name,omitempty"`

	// AliasMountAccessor is the accessor of the auth mount the external group
	// alias belongs to. Optional.
	AliasMountAccessor *string `json:"alias_mount_accessor,omitempty"`

	// Provider is the source provider token (for example "vault"). Optional
	// boundary metadata.
	Provider *string `json:"provider,omitempty"`

	// CollectorInstanceID is the collector boundary token. Optional boundary
	// metadata.
	CollectorInstanceID *string `json:"collector_instance_id,omitempty"`

	// RedactionPolicyVersion is the redaction policy token the producer
	// applied. Optional boundary metadata.
	RedactionPolicyVersion *string `json:"redaction_policy_version,omitempty"`
}
