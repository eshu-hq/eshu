// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package inventory

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// SecretsIAMProjectVaultInventoryBinding declares this package's verified
// reducer consumption of the Vault structural kinds into
// vault_inventory_current (#12262). Build-time metadata only.
var SecretsIAMProjectVaultInventoryBinding = contract.Bind(contract.Binding{
	ID: "inventory/inventory_project_vault", FamilyID: "secrets_iam",
	ReducerDir: "go/internal/reducer/vault/inventory", Symbol: "ProjectVaultInventory",
	Kinds: []string{
		"vault_acl_policy", "vault_auth_mount", "vault_auth_role", "vault_identity_alias",
		"vault_identity_entity", "vault_identity_group", "vault_kv_metadata", "vault_secret_engine_mount",
	},
})
