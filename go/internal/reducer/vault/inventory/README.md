# internal/reducer/vault/inventory

Projects Vault structural facts into `vault_inventory_current`
(migration 501, #12262). Runs as a hook inside the `secrets_iam_trust_chain`
handler.

## Flow

```text
Vault collector -> vault_* facts (+ secrets_iam_coverage_warning)
  -> projector/access/posture trust-chain intent -> SecretsIAMTrustChainHandler
  -> trust-chain read-model write commits
  -> Projector.ProjectVaultInventory(scope, generation)
  -> factload.LoadFactsForKinds(8 vault kinds + coverage warning)
  -> buildWrite -> pgvault.Store.Replace (fenced)
```

| Kind | `entity_kind` | `entity_key` |
|---|---|---|
| `vault_auth_mount` | `auth_mount` | `mount_join_key` |
| `vault_auth_role` | `auth_role` | `role_join_key` |
| `vault_acl_policy` | `acl_policy` | `policy_join_key` |
| `vault_secret_engine_mount` | `secret_engine_mount` | `mount_join_key` |
| `vault_kv_metadata` | `kv_metadata` | `mount_join_key|kv_path_fingerprint` |
| `vault_identity_entity` | `identity_entity` | `entity_join_key` |
| `vault_identity_alias` | `identity_alias` | `alias_id_fingerprint` |
| `vault_identity_group` | `identity_group` | `group_join_key` |

## Snapshot and prune

The Vault collector emits a full snapshot per generation. A generation is a
complete snapshot unless it carries a `secrets_iam_coverage_warning` or a
fact this projection quarantined. A complete snapshot prunes the scope's rows
it no longer lists, under a fence at the generation's highest fencing token
and latest `observed_at`; a partial one only upserts and deletes on
tombstones, so an unreadable path never erases rows.

A generation with no Vault rows to write (no entries, no tombstones, and no
complete snapshot), which is every AWS, Kubernetes, and GCP trust-chain scope,
skips the store entirely: no Postgres transaction, no advisory lock, and no
completion log. Quarantined facts in such a generation are still returned.

`ProjectVaultInventory` returns its quarantined facts without recording them.
The `secrets_iam_trust_chain` handler decodes the same `vault_auth_role`,
`vault_acl_policy`, and `vault_kv_metadata` facts, so it merges both lists
with `factdecode.DedupeQuarantined` and records each malformed fact once.

## Security

Mount `description`, `default_lease_ttl_seconds`, `max_lease_ttl_seconds`,
and accessors are never copied. ACL rules keep paths, capabilities,
`denied_parameters_present`, and allowed parameter names only. The store's
`security_test.go` enforces the column and field invariant.

## Telemetry

- `eshu_dp_current_state_read_model_rows_total{table="vault_inventory_current", outcome}`
  (`projected`, `stale_skipped`, `deleted`, `pruned`, `quarantined`,
  `superseded`).
- `eshu_dp_reducer_input_invalid_facts_total` under domain
  `secrets_iam_trust_chain`, recorded once per malformed fact by the hosting
  handler after it dedupes this projection's quarantine list with its own.
- Span attributes `vault_inventory.stale_skipped`, `vault_inventory.pruned`,
  `vault_inventory.snapshot`, `vault_inventory.fence_rejection_reason`.
- Log `vault inventory read model projection completed` (not emitted when the
  generation has no Vault rows and the write is skipped).

## Contract

`fact_bindings.go` binds all eight Vault kinds to `ProjectVaultInventory`.
