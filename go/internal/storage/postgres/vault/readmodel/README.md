# internal/storage/postgres/vault/readmodel

Writer for `vault_inventory_current` (migration 501, #12262): the structural
inventory of one Vault cluster scope.

## Entity kinds and keys

| `entity_kind` | `entity_key` (collector join key) |
|---|---|
| `auth_mount` | `mount_join_key` |
| `auth_role` | `role_join_key` |
| `acl_policy` | `policy_join_key` |
| `secret_engine_mount` | `mount_join_key` |
| `kv_metadata` | `mount_join_key` + `|` + `kv_path_fingerprint` |
| `identity_entity` | `entity_join_key` |
| `identity_alias` | `alias_id_fingerprint` |
| `identity_group` | `group_join_key` |

## Write contract

- `Store.Replace(ctx, Write)` runs one transaction through `fenced.ScopeTx`:
  advisory lock on `(vault_inventory_current, scope)`, superseded-generation
  skip, batched fenced upserts, fenced tombstone deletes, then the snapshot
  prune when `Write.Snapshot` is set.
- Fence: the #12769 generation-aware rule (see
  [`fenced`](../../fenced/README.md)); each entry binds its own fact's
  generation.
- Prune: only for a complete snapshot (no `secrets_iam_coverage_warning` in
  the generation). A row is pruned only when the snapshot fence strictly
  outranks it, so a late retry of an older snapshot never deletes newer rows.
- Duplicate keys in one write keep the entry whose fence wins.
  An empty fence generation resolves to the write's generation before
  fences are ranked, so the winner matches the SQL fencing guard.

## Security invariant

No secret value, token, lease, or credential column or field. `Metadata` is a
closed struct (no map), with no description or TTL field. `security_test.go`
reflects over the columns and the `Entry`, `Rule`, and `Metadata` fields and
fails on any forbidden fragment; `fencing_token` is the only allowlisted name.

## Proof

- `store_test.go` -- validation before SQL, own-generation binding, snapshot
  prune arguments and strict fence, partial generation never prunes,
  superseded skip, rules/metadata encoding.
- `security_test.go` -- the invariant above.
- `store_live_test.go` and `plans_live_test.go` -- live PostgreSQL proofs.
  Both skip unless `ESHU_VAULT_INVENTORY_READ_MODEL_PROOF_DSN` and `ESHU_VAULT_INVENTORY_READ_MODEL_PROOF_DISPOSABLE=1` are set, and run in
  the scheduled `postgres-scheduled` workflow. `store_live_helpers_test.go`
  holds their shared setup and `export_test.go` exposes the shipped
  statements to the plan proof.
  `store_live_test.go` proves identical-replay convergence, a complete
  generation pruning objects it no longer lists, a superseded late retry, a
  partial generation that never prunes, a stale-token skip, a fenced tombstone
  delete, and two concurrent same-scope writers converging on the higher
  token. `plans_live_test.go` proves the upsert's conflict arbiter, the
  tombstone delete, and the snapshot prune use the primary key over 20000 rows
  in 40 scopes, and that each of the six secondary indexes can serve its filter
  shape. Those cases disable sequential scans, so they prove usability, not
  planner preference; reader plan proofs land with the readers (#12264).

The store emits no telemetry. The reducer vault
inventory projector records
`eshu_dp_current_state_read_model_rows_total{table="vault_inventory_current"}`,
its span, and its completion log.
