# internal/reducer/gcp/iam

Reducer domain `gcp_iam_binding_read_model` (#12262). It projects one scope
generation's `gcp_iam_policy_observation` facts into the
`gcp_iam_bindings_current` Postgres read model
([`storage/postgres/gcp/iam/readmodel`](../../../storage/postgres/gcp/iam/readmodel/README.md)).

## Flow

```mermaid
flowchart LR
  P["projector/cloud/gcp BuildIAMBindingReadModelReducerIntent"] --> Q["reducer queue: gcp_iam_binding_read_model"]
  Q --> H["Handler.Handle"]
  H --> L["factload.LoadFactsForKinds (observation + gcp_collection_warning)"]
  L --> B["buildWrite"]
  B --> S["pgiam.Store.Replace (fenced.ScopeTx)"]
```

## Rules

- One row per observation, keyed by `pgiam.KeyFor(full_resource_name,
  asset_type, role, condition_fingerprint)`. Many roles on one resource stay
  separate rows, and so does the same role with and without a condition.
- Only the intent's own scope and generation are read.
- Duplicate keys in one generation keep the greater fence, then the greater
  fact id.
- Tombstoned observations become fenced deletions.
- Complete snapshot (prunes absent rows) unless the generation carries a live
  `gcp_collection_warning`, a quarantined fact, or a skipped fact.
- A missing required field is quarantined as `input_invalid`. A decodable fact
  with a blank `full_resource_name`, `asset_type`, or `role`, or a live fact
  with no fingerprinted member, writes no row and counts as `skipped`.
- `member_principals` entries matching `user:` or `group:` (case-insensitive,
  also behind `deleted:`) are dropped and counted as `principal_filtered`.
  The completion log then logs at WARN. The principal value itself is never
  logged.
- No graph writes. `gcp_resource_materialization` and the CloudResource node
  writer are untouched.

## Telemetry

- `eshu_dp_current_state_read_model_rows_total{table="gcp_iam_bindings_current"}`
  with `outcome` = `projected`, `stale_skipped`, `deleted`, `pruned`,
  `quarantined`, `superseded`, `skipped`, or `principal_filtered`.
- `eshu_dp_reducer_input_invalid_facts_total` for quarantined facts.
- Span attributes `gcp_iam.stale_skipped`, `gcp_iam.pruned`,
  `gcp_iam.skipped`, `gcp_iam.principals_filtered`, `gcp_iam.snapshot`
  (`complete` or `partial`), and `gcp_iam.fence_rejection_reason`.
- Log `gcp iam binding read model projection completed` with counts only. It
  logs at WARN on `stale_fence` or when any principal was filtered.

## Proof

`handler_test.go` covers one row per role and condition, the own-generation
filter, the complete-snapshot fence, personal-principal filtering, warning,
quarantine and skip partials, tombstone deletions, port validation,
load and write error propagation, and replay determinism.

## Not here

There is no read API yet. The read surface belongs with #12264.
