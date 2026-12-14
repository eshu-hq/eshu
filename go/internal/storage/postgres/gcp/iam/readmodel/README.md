# internal/storage/postgres/gcp/iam/readmodel

Writer for `gcp_iam_bindings_current` (migration 502, #12262): the current
GCP IAM policy bindings of one GCP collector scope.

## Rows and keys

One row per `gcp_iam_policy_observation` fact, keyed by
`(scope_id, binding_key)`. `KeyFor(full_resource_name, asset_type, role,
condition_fingerprint)` hashes the collector's own stable-key inputs, length
prefixed, so:

- one resource with many roles is one row per role (no aggregation);
- the same role with and without an IAM condition is two rows;
- two scopes that observe the same binding each keep their own row. Readers
  dedupe by `binding_key`.

The table carries no `cloud_resource_uid`: IAM observations carry no
location, so they cannot name the CloudResource node exactly. It carries no
member count either, because the collector truncates large member lists.

## Write contract

- `Store.Replace(ctx, Write)` runs one transaction through `fenced.ScopeTx`:
  advisory lock on `(gcp_iam_bindings_current, scope)`, superseded-generation
  skip, batched fenced upserts, fenced tombstone deletes, then the snapshot
  prune when `Write.Snapshot` is set.
- Fence: the #12769 generation-aware rule (see
  [`fenced`](../../../fenced/README.md)); each binding binds its own fact's
  generation.
- Prune: only for a complete snapshot. The reducer leaves `Snapshot` nil when
  the generation carries a `gcp_collection_warning` or a quarantined fact. A
  row is pruned only when the snapshot fence strictly outranks it.
- Duplicate keys in one write keep the binding whose fence wins.
  An empty fence generation resolves to the write's generation before
  fences are ranked, so the winner matches the SQL fencing guard.
- `members` is stored sorted by fingerprint and `member_principals` sorted
  and distinct, so replays write identical rows.

## Privacy invariant

`members` holds only `member_class` and `member_fingerprint` pairs.
`member_principals` holds only non-personal principals (service accounts,
principal sets, special groups). `PersonalPrincipal` matches `user:` and
`group:`, case-insensitive and behind any `deleted:` prefix. `Replace`
rejects a write that carries one before any SQL runs. The reducer filters and
counts such principals first, so this check is defense in depth.

## Proof

- `store_test.go` -- key derivation, personal-principal matching, validation
  before SQL, own-generation binding, sorted principals, duplicate-key fence
  winner, snapshot prune arguments and strict fence, partial generation never
  prunes, superseded skip.
- `store_live_test.go` and `plans_live_test.go` -- live PostgreSQL proofs.
  Both skip unless `ESHU_GCP_IAM_BINDINGS_READ_MODEL_PROOF_DSN` and `ESHU_GCP_IAM_BINDINGS_READ_MODEL_PROOF_DISPOSABLE=1` are set, and run in
  the scheduled `postgres-scheduled` workflow. `store_live_helpers_test.go`
  holds their shared setup and `export_test.go` exposes the shipped
  statements to the plan proof.
  `store_live_test.go` proves identical-replay convergence, a complete
  generation pruning bindings it no longer lists, a superseded late retry, a
  partial generation that never prunes, a stale-token skip, a fenced tombstone
  delete, and two concurrent same-scope writers converging on the higher
  token. `plans_live_test.go` proves the upsert's conflict arbiter, the
  tombstone delete, and the snapshot prune use the primary key over 20000 rows
  in 40 scopes, and that the primary key is the table's only index.

The store emits no telemetry. The reducer
`gcp_iam_binding_read_model` handler records
`eshu_dp_current_state_read_model_rows_total{table="gcp_iam_bindings_current"}`,
its span attributes, and its completion log.
