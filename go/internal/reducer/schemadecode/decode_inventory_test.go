// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schemadecode

import (
	"testing"

	gcpv1 "github.com/eshu-hq/eshu-sdk/factschema/gcp/v1"
	secretsiamv1 "github.com/eshu-hq/eshu-sdk/factschema/secretsiam/v1"
	workitemv1 "github.com/eshu-hq/eshu-sdk/factschema/workitem/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

// inventoryDecodeCases covers the eshu-hq/eshu#12262 seams: the Vault kinds
// the vault_inventory_current projector decodes (auth and secret engine
// mounts, identity entities, aliases, and groups), the GCP IAM policy
// observation the gcp_iam_binding_read_model domain projects into
// gcp_iam_bindings_current, and the Jira work-item kinds the
// work_item_read_model domain projects into work_items_current.
func inventoryDecodeCases() []decodeCase {
	vaultSource := map[string]any{
		"vault_cluster_id":         "vault-prod",
		"provider":                 "vault",
		"collector_instance_id":    "vault-1",
		"redaction_policy_version": "v1",
	}
	with := func(extra map[string]any) map[string]any {
		out := make(map[string]any, len(vaultSource)+len(extra))
		for k, v := range vaultSource {
			out[k] = v
		}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}
	return []decodeCase{
		{
			name: "VaultAuthMount", kind: "vault_auth_mount", target: &secretsiamv1.VaultAuthMount{},
			decode:        func(env facts.Envelope) (any, error) { return DecodeVaultAuthMount(env) },
			requiredField: "mount_join_key",
			spotFields:    with(map[string]any{"auth_method": "kubernetes", "mount_join_key": "sys/auth/kubernetes"}),
		},
		{
			name: "VaultSecretEngineMount", kind: "vault_secret_engine_mount", target: &secretsiamv1.VaultSecretEngineMount{},
			decode:        func(env facts.Envelope) (any, error) { return DecodeVaultSecretEngineMount(env) },
			requiredField: "mount_join_key",
			spotFields:    with(map[string]any{"mount_type": "kv", "mount_join_key": "sys/mounts/secret"}),
		},
		{
			name: "VaultIdentityEntity", kind: "vault_identity_entity", target: &secretsiamv1.VaultIdentityEntity{},
			decode:        func(env facts.Envelope) (any, error) { return DecodeVaultIdentityEntity(env) },
			requiredField: "entity_join_key",
			spotFields:    with(map[string]any{"entity_join_key": "identity/entity/app"}),
		},
		{
			name: "VaultIdentityAlias", kind: "vault_identity_alias", target: &secretsiamv1.VaultIdentityAlias{},
			decode:        func(env facts.Envelope) (any, error) { return DecodeVaultIdentityAlias(env) },
			requiredField: "alias_id_fingerprint",
			spotFields: with(map[string]any{
				"alias_id_fingerprint": "fp-alias", "entity_join_key": "identity/entity/app", "mount_join_key": "sys/auth/kubernetes",
			}),
		},
		{
			name: "VaultIdentityGroup", kind: "vault_identity_group", target: &secretsiamv1.VaultIdentityGroup{},
			decode:        func(env facts.Envelope) (any, error) { return DecodeVaultIdentityGroup(env) },
			requiredField: "group_join_key",
			spotFields:    map[string]any{"group_join_key": "identity/group/platform"},
		},
		{
			name: "GCPIAMPolicyObservation", kind: "gcp_iam_policy_observation", target: &gcpv1.IAMPolicyObservation{},
			decode:        func(env facts.Envelope) (any, error) { return DecodeGCPIAMPolicyObservation(env) },
			requiredField: "full_resource_name",
			spotFields: map[string]any{
				"full_resource_name": "//storage.googleapis.com/projects/_/buckets/b",
				"asset_type":         "storage.googleapis.com/Bucket",
				"role":               "roles/storage.objectViewer",
			},
		},
		{
			name: "WorkItemRecord", kind: "work_item.record", target: &workitemv1.WorkItemRecord{},
			decode:        func(env facts.Envelope) (any, error) { return DecodeWorkItemRecord(env) },
			requiredField: "work_item_key",
			spotFields:    map[string]any{"provider": "jira", "provider_work_item_id": "10001", "work_item_key": "OPS-1"},
		},
		{
			name: "WorkItemExternalLink", kind: "work_item.external_link", target: &workitemv1.WorkItemExternalLink{},
			decode:        func(env facts.Envelope) (any, error) { return DecodeWorkItemExternalLink(env) },
			requiredField: "provider",
			spotFields:    map[string]any{"provider": "jira", "work_item_key": "OPS-1"},
		},
	}
}

// TestInventoryDecodeSeams proves every #12262 schemadecode wrapper decodes a
// populated payload and quarantines a payload missing its required identity
// field as input_invalid.
func TestInventoryDecodeSeams(t *testing.T) {
	t.Parallel()
	runDecodeCases(t, inventoryDecodeCases())
}
