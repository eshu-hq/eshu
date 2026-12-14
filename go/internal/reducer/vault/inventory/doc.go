// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package inventory projects a scope generation's HashiCorp Vault structural
// facts into vault_inventory_current (#12262).
//
// [Projector.ProjectVaultInventory] runs inside the secrets_iam_trust_chain
// handler after the trust-chain read models commit. It loads the
// generation's own vault_auth_mount, vault_auth_role, vault_acl_policy,
// vault_secret_engine_mount, vault_kv_metadata, vault_identity_entity,
// vault_identity_alias, and vault_identity_group facts, decodes them through
// the contracts seam, and hands one write to [Writer] (the
// storage/postgres/vault/readmodel store). The Vault collector emits a full
// snapshot per generation, so the write prunes rows the snapshot no longer
// lists, under a fence at the generation's highest token and latest
// observed_at, unless the generation is partial: it carries a
// secrets_iam_coverage_warning or a fact this projection quarantined. A
// partial generation only upserts and deletes on tombstones.
//
// SECURITY INVARIANT: only structural fields reach the table. Mount
// descriptions, lease TTLs, and every secret value, token, or credential
// field are never copied; the store's typed Entry and Metadata have no field
// to hold them.
//
// The projector records eshu_dp_current_state_read_model_rows_total
// {table="vault_inventory_current"}, span attributes vault_inventory.*, and
// the "vault inventory read model projection completed" log. It returns its
// quarantined facts without recording them; the hosting handler dedupes them
// against its own decode of the shared Vault facts and records
// eshu_dp_reducer_input_invalid_facts_total once per malformed fact.
package inventory
