# internal/reducer/kubernetes/objects

Projects `kubernetes_live` object facts into the
`kubernetes_live_objects_current` Postgres read model. The store is
`internal/storage/postgres/kubernetes`; the fleet object surfaces read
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
- `ExtractGitOpsExtras`, `GitOpsExtras`, `IsInClusterDestinationServer` —
  shared pure helper called after `DecodeKubernetesLiveGitOpsApplication` to
  extract credential-stripped multi-source repository URLs, allowlisted
  `sources` metadata, and destination cluster identity.
- `PlatformResource`, `PlatformResourceCrossplaneSummary`,
  `PlatformFamilyCrossplane`, `DecodePlatformResource`, `ParsePlatformGVR`,
  `ResolvePlatformResourceKind`, `StripPackageRefCredentials` — shared
  `kubernetes_live.platform_resource` decoder, validator, and credential
  stripper reused by `internal/reducer/kubernetes/topology` so both domains
  enforce identical quarantine and denylist rules.

## Rules

| Rule | Behaviour |
| --- | --- |
| Cluster | Intent `cluster_id` wins. When blank, the single cluster the objects and tombstones name is used. An object or tombstone naming another cluster is quarantined on `cluster_id` and blocks the prune. |
| Secret source | `observation_source` must be `inferred_ref` or `live_metadata` (exact). Anything else is quarantined by the decode seam. |
| Completeness | Full-cluster prune runs only when the intent is `reconcile_complete`, no warning has a blocking reason, and nothing was quarantined (`PruneStatus="applied"`). On partial snapshots with zero quarantined facts, at least one active same-cluster blocking warning explaining partialness, and every blocking warning matching a known non-`namespaces` scope (bare collector token or canonical `<group>/<version>/<resource>` token), observed static kinds whose required collector scopes had zero blocking warnings prune per-kind (`PruneKinds`, `PruneStatus="partial_applied"`). Dynamic Crossplane kinds, warned kinds, `Secret` when any workload/ingress/externalsecrets/secretproviderclasses scope is warned, empty kinds, foreign-cluster warnings, unknown scopes, benign-only warnings, and zero-warning partials fail closed. Benign reasons: `invalid_owner_reference`, `selector_ambiguous`. Unknown reasons block. |
| Tombstones | An `IsTombstone` fact becomes a deletion under the store fencing rule, partial or complete. A tombstone-only generation resolves its cluster from the tombstone `cluster_id`. A missing `object_id` is quarantined on `object_id`, a zero `ObservedAt` on `observed_at`. |
| Prune bounds | Watermark = earliest `ObservedAt` among loaded facts; fencing token = highest `FencingToken`, with `HasFencingToken` set whenever any fact loaded (token 0 included). An empty generation leaves the store to resolve the fence. |
| Joins | `environment` comes from the namespace label binding the namespace domain decided. `node_instance_type` comes from the Node with the pod's `node_name`, same generation. |
| Kind | From the GVR resource (`deployments` → `Deployment`, `applicationsets` → `ApplicationSet`, and the seven static `platform_resource` GVRs), `route_kind`, or `source_kind`; fixed per fact kind otherwise. For `platform_resource` with `family == "crossplane"` only, an unmapped custom GVR projects the validated PascalCase payload `kind`; any other unmapped GVR or `family`/GVR mismatch is quarantined as `input_invalid`. Built-in resource names (`roles`, `secrets`, and so on) are denied under every group, with one group-qualified exception: `roles` under `<service>.aws.upbound.io` or `<service>.aws.m.upbound.io` (lowercase, non-empty service prefix, for example `iam.aws.upbound.io`) is an Upbound AWS IAM Role managed resource and projects as kind `Role`. `rbac.authorization.k8s.io`, bare `aws.upbound.io`, and every other group or resource stay denied. |

`owning_repo_id` is not populated by this unit.

## Security

No Secret or ConfigMap value is stored (the facts carry none). Annotations
are never stored; only the Argo CD tracking-id app name is read from them.
`metadata_summary` is built field by field from a per-kind list, never by
marshaling a decoded struct. Userinfo, query strings, and fragments in GitOps
`repo_url`, `sources[].repo_url`, `source_repo_urls[]`, and
`destination_server` are removed, and `sources[]` keeps only the strict
allowlist (`repo_url`, `path`, `chart`, `target_revision`, `ref`). The strip
fails closed:
only a hierarchical URL (scheme and host, userinfo removed) or a strict
SCP-style `user@host:path` remote is kept, and any other value still holding
`@`, `?`, `#`, or `;`, or that does not parse, is dropped. A tombstone whose
`cluster_id` is present but not a string is quarantined on `cluster_id`. `redaction_test.go` fills every decoded
field with a canary and fails if a field outside the stored list reaches a
row.

## Telemetry

- `eshu_dp_kubernetes_live_objects_rows_total{outcome}` — `projected`,
  `stale_skipped`, `deleted`, `pruned`, `quarantined`.
- Log `kubernetes live objects projection completed` with cluster, counts,
  `complete`, `superseded`, `prune_status` (`applied`, `partial_applied`,
  `not_complete`, `no_watermark`, `not_active`, `superseded`, `no_cluster`),
  `prune_kinds_count`, `prune_fence_source`, and duration.
- Quarantined facts also go through `decode.RecordQuarantinedFacts`
  (`eshu_dp_reducer_input_invalid_facts_total`) in the handler.

## Verification

```bash
GOTOOLCHAIN=go1.26.12 go -C go test -race -count=1 ./internal/reducer/kubernetes/objects
```
