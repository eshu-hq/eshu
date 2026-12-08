# internal/reducer/kubernetes/objects

Projects `kubernetes_live` object facts into the
`kubernetes_live_objects_current` Postgres read model (#12230). The store is
`internal/storage/postgres/kubernetes`; the #12232 fleet object surfaces read
the table.

## Where it runs

`KubernetesNamespaceMaterializationHandler` (domain
`kubernetes_namespace_materialization`) calls `Projector.Project` when its
`ObjectsProjector` field is wired. That domain already runs once per cluster
scope generation, including a complete-but-empty snapshot, so no new domain
or worker lane is needed. `cmd/reducer` wires
`objects.NewProjector(pgkubernetes.NewStore(database), instruments)`.

## Exported Surface

- `Projector` / `NewProjector` / `Projector.Project` — one generation in, one
  store transaction out.
- `Writer` — the store seam; `*pgkubernetes.Store` implements it.
- `Request`, `Result` — input generation and per-run outcome, including the
  `Quarantined` facts the caller records.
- `FactKinds`, `IsObjectFactKind` — the kinds the handler must load.
- `ErrConflictingClusters` — facts name more than one cluster and the intent
  names none.
- `PruneStatusNoCluster` — no cluster could key the rows; nothing written.

## Rules

| Rule | Behaviour |
| --- | --- |
| Cluster | Intent `cluster_id` wins. When blank, the single cluster the facts name is used. A fact naming another cluster is quarantined on `cluster_id`. |
| Secret source | `observation_source` must be `inferred_ref` or `live_metadata` (exact). Anything else is quarantined by the decode seam. |
| Completeness | Prune only when the intent is `reconcile_complete`, no warning has a blocking reason, and nothing was quarantined. Benign reasons: `invalid_owner_reference`, `selector_ambiguous`. Unknown reasons block. |
| Tombstones | An `IsTombstone` fact becomes a deletion under the store fencing rule, partial or complete. |
| Prune bounds | Watermark = earliest `ObservedAt` among loaded facts; fencing token = highest `FencingToken`. |
| Joins | `environment` comes from the namespace label binding the namespace domain decided. `node_instance_type` comes from the Node with the pod's `node_name`, same generation. |
| Kind | From the GVR resource (`deployments` → `Deployment`), `route_kind`, or `source_kind`; fixed per fact kind otherwise. |

`owning_repo_id` is not populated by this unit.

## Security

No Secret or ConfigMap value is stored (the facts carry none). Annotations
are never stored; only the Argo CD tracking-id app name is read from them.
`metadata_summary` is built field by field from a per-kind list, never by
marshaling a decoded struct. URL credentials in GitOps `repo_url` and
`destination_server` are removed. `redaction_test.go` fills every decoded
field with a canary and fails if a field outside the stored list reaches a
row.

## Telemetry

- `eshu_dp_kubernetes_live_objects_rows_total{outcome}` — `projected`,
  `stale_skipped`, `deleted`, `pruned`, `quarantined`.
- Log `kubernetes live objects projection completed` with cluster, counts,
  `complete`, `superseded`, `prune_status`, and duration.
- Quarantined facts also go through `factdecode.RecordQuarantinedFacts`
  (`eshu_dp_reducer_input_invalid_facts_total`) in the handler.

## Verification

```bash
GOTOOLCHAIN=go1.26.11 go -C go test -race -count=1 ./internal/reducer/kubernetes/objects
```
