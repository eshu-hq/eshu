// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import "github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"

// Table is the read-model table this package writes.
const Table = "vault_inventory_current"

// EntityKind names one Vault structural object class.
type EntityKind string

// The closed set of entity kinds vault_inventory_current stores.
const (
	KindAuthMount         EntityKind = "auth_mount"
	KindAuthRole          EntityKind = "auth_role"
	KindACLPolicy         EntityKind = "acl_policy"
	KindSecretEngineMount EntityKind = "secret_engine_mount"
	KindKVMetadata        EntityKind = "kv_metadata"
	KindIdentityEntity    EntityKind = "identity_entity"
	KindIdentityAlias     EntityKind = "identity_alias"
	KindIdentityGroup     EntityKind = "identity_group"
)

var knownKinds = map[EntityKind]bool{
	KindAuthMount: true, KindAuthRole: true, KindACLPolicy: true, KindSecretEngineMount: true,
	KindKVMetadata: true, KindIdentityEntity: true, KindIdentityAlias: true, KindIdentityGroup: true,
}

// Known reports whether k is one of the stored entity kinds.
func (k EntityKind) Known() bool { return knownKinds[k] }

// Key identifies one row inside a scope. EntityKey is the kind's collector
// join key.
type Key struct {
	EntityKind EntityKind
	EntityKey  string
}

// Rule is one parsed ACL policy path rule: structure only. A rule never
// carries a parameter value, only whether denied parameters exist and the
// names of allowed parameters.
type Rule struct {
	Path                    string   `json:"path,omitempty"`
	PathFingerprint         string   `json:"path_fingerprint,omitempty"`
	PathDepth               int      `json:"path_depth,omitempty"`
	Capabilities            []string `json:"capabilities,omitempty"`
	DeniedParametersPresent bool     `json:"denied_parameters_present,omitempty"`
	AllowedParametersKeys   []string `json:"allowed_parameters_keys,omitempty"`
}

// Metadata is the closed set of non-secret structural fields a row may carry
// beyond its typed columns, stored in the metadata JSONB column. It is a
// struct, never a map, so no collector field can reach the table without a
// reviewed field here. Free-text descriptions and lease TTLs are deliberately
// absent.
type Metadata struct {
	MountJoinKey            string   `json:"mount_join_key,omitempty"`
	MountType               string   `json:"mount_type,omitempty"`
	KVVersion               string   `json:"kv_version,omitempty"`
	EngineVersion           string   `json:"engine_version,omitempty"`
	Local                   *bool    `json:"local,omitempty"`
	PolicyJoinKeys          []string `json:"policy_join_keys,omitempty"`
	BoundAWSARNs            []string `json:"bound_aws_arns,omitempty"`
	BoundGCPServiceAccounts []string `json:"bound_gcp_service_accounts,omitempty"`
	BoundAudiences          []string `json:"bound_audiences,omitempty"`
	BoundClaimsKeys         []string `json:"bound_claims_keys,omitempty"`
	AliasNameSource         string   `json:"alias_name_source,omitempty"`
	KVPathFingerprint       string   `json:"kv_path_fingerprint,omitempty"`
	PathDepth               int      `json:"path_depth,omitempty"`
	CurrentVersion          *int64   `json:"current_version,omitempty"`
	MaxVersions             *int64   `json:"max_versions,omitempty"`
	CASRequired             *bool    `json:"cas_required,omitempty"`
	CustomMetadataKeys      []string `json:"custom_metadata_keys,omitempty"`
	EntityJoinKey           string   `json:"entity_join_key,omitempty"`
	EntityID                string   `json:"entity_id,omitempty"`
	Disabled                *bool    `json:"disabled,omitempty"`
	AliasCount              *int64   `json:"alias_count,omitempty"`
	GroupCount              *int64   `json:"group_count,omitempty"`
	GroupIDs                []string `json:"group_ids,omitempty"`
	GroupID                 string   `json:"group_id,omitempty"`
	GroupType               string   `json:"group_type,omitempty"`
	MemberEntityIDs         []string `json:"member_entity_ids,omitempty"`
	MemberGroupIDs          []string `json:"member_group_ids,omitempty"`
}

// Entry is one vault_inventory_current row. Fence is the source fact's
// fence; an empty Fence.GenerationID means the write's own generation.
// SECURITY INVARIANT: no field holds a secret value, token, lease, or
// credential.
type Entry struct {
	fenced.Fence
	Key
	FactID                      string
	VaultClusterID              string
	Namespace                   string
	MountPath                   string
	AuthMethod                  string
	EngineType                  string
	RoleName                    string
	PolicyName                  string
	KVPath                      string
	GroupName                   string
	EntityName                  string
	AliasName                   string
	Capabilities                []string
	PolicyNames                 []string
	BoundServiceAccountJoinKeys []string
	BoundServiceAccounts        []string
	BoundNamespaces             []string
	ConfiguredRoles             []string
	Rules                       []Rule
	RuleCount                   int
	Metadata                    Metadata
}

// Deletion removes one row on tombstone evidence, under the fence.
type Deletion struct {
	fenced.Fence
	Key
}

// Write is one scope generation's Vault inventory. Snapshot, when set, marks
// the write as a complete snapshot (no coverage warning): rows of the scope
// that Entries no longer lists are pruned when Snapshot's fence strictly
// outranks them. A partial generation leaves Snapshot nil and only upserts
// and deletes on tombstones.
type Write struct {
	ScopeID      string
	GenerationID string
	Entries      []Entry
	Deletions    []Deletion
	Snapshot     *fenced.Fence
}

// Result reports what one Write changed. Superseded means the scope's active
// generation moved on, so nothing was written.
type Result struct {
	Superseded   bool
	Upserted     int64
	StaleSkipped int64
	Deleted      int64
	Pruned       int64
}
