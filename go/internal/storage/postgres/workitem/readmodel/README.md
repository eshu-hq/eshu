# internal/storage/postgres/workitem/readmodel

Writer for `work_items_current` (migration 501, #12262): one row per Jira
issue, with labels, components, fix versions, sprint, epic, issue links, and
the issue's external links aggregated from the same generation.

## Write contract

- Key: `(scope_id, provider, provider_work_item_id)`. `work_item_key` is
  indexed, not keyed.
- `Store.Upsert(ctx, Write)` runs one transaction through `fenced.ScopeTx`:
  advisory lock on `(work_items_current, scope)`, superseded-generation skip,
  batched fenced upserts, then fenced tombstone deletes.
- Fence: the #12769 generation-aware rule (see
  [`fenced`](../../fenced/README.md)). Each item binds its own fact's
  generation; an empty generation means the write's.
- Never prunes: the Jira collector is incremental, so an absent issue is
  unchanged, not deleted. Only a tombstoned `work_item.record` deletes a row.
- Duplicate keys in one write keep the item whose fence wins.
  An empty fence generation resolves to the write's generation before
  fences are ranked, so the winner matches the SQL fencing guard.
- `updated_at`, `created_at`, `resolved_at` are provider times;
  `row_updated_at` is Eshu's write time.

## Privacy

`WorkItem` has no assignee or reporter field. `ExternalLink` keeps only the
collector's sanitized URL, repository URL, and pull request URL.

## Proof

- `store_test.go` -- validation before any SQL, own-generation binding,
  duplicate resolution, superseded skip, tombstone fence args, JSON/array
  encoding (uses `fenced/fake`).
- `store_live_test.go` and `plans_live_test.go` -- live PostgreSQL proofs.
  Both skip unless `ESHU_WORK_ITEMS_READ_MODEL_PROOF_DSN` and `ESHU_WORK_ITEMS_READ_MODEL_PROOF_DISPOSABLE=1` are set, and run in
  the scheduled `postgres-scheduled` workflow. `store_live_helpers_test.go`
  holds their shared setup and `export_test.go` exposes the shipped
  statements to the plan proof.
  `store_live_test.go` proves identical-replay convergence, a newer
  generation replacing a row without pruning issues it did not carry, a
  superseded late retry, a stale-token skip, a fenced tombstone delete, and two
  concurrent same-scope writers converging on the higher token.
  `plans_live_test.go` proves the upsert's conflict arbiter and the tombstone
  delete use the primary key over 20000 rows in 40 scopes, and that each of the
  ten secondary indexes can serve its filter shape. Those cases disable
  sequential scans, so they prove usability, not planner preference; reader
  plan proofs land with the readers (#12264).

The store emits no telemetry. The reducer
`work_item_read_model` projector records
`eshu_dp_current_state_read_model_rows_total{table="work_items_current"}`, its
span, and its completion log.
