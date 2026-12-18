# Impact trace helpers

## Purpose

`deployment` holds the non-method helpers behind the impact handler family
(Issue #6060, lane B): deployment-trace readers and shapers, GitOps/OCI/K8s
source collectors, live-evidence probes and stores, identity anchors,
bounds, controller-entity builders, and response shaping
(`BuildDeploymentTraceResponse` and its fields). Nothing here declares an
`ImpactHandler` method.

## Ownership boundary

This package owns pure family logic over the `querycontract` ports. The
`impact` package imports `deployment`, never the reverse; neither imports
the query root. Production drivers, service-story shaping, and entity
handling stay in root and reach this package only through data, never
through imports.

`BuildDeploymentTraceResponse` takes a caller-built, non-nil overview map
(see `impact/README.md` for the derivation contract): counts that are pure
functions of the fields derive inside, evidence lists attach only when
absent, and `deployment_truth_tier` stays caller-owned.

NornicDB: `ResolveWorkloadSelector` no longer renders the multi-line scoped
`WHERE` group that was unreliable on the pinned NornicDB v1.3.3 image
(#6786). For a scoped caller the name read carries the single-line SHAPE-A
`querycontract.WorkloadScopePredicate` on its `WHERE` line, so the candidate
bound counts granted rows only, and Go re-checks every row with
`WorkloadGrantAdmitted`. Unscoped reads are unfiltered. Past the 128-term
SHAPE-A cap the predicate drops the overflow grants' `DEFINES` terms and fails
closed; the read then emits `eshu_dp_query_scope_grant_inline_capped_total`
with reason `deployment_trace_selector`. See `querycontract`'s README for the detail and
`querycontract.WorkloadGrantAdmitted`. Ambiguity counts distinct admitted
workload ids, so duplicate rows for one workload are not ambiguous and a second
id past the first two rows is still caught. An over-bound name page returns
`querycontract.ErrWorkloadSelectorCandidatesExceedBound`, which the `impact`
handlers write as a count-free 409. `reason=grant_denied` is counted once, and
only when neither the id lookup nor the name lookup admitted a workload.

## Exported surface

The exported surface is described in [doc.go](doc.go). Exports exist for
cross-package callers: the `impact` handlers, staying root tests that pin
query text and store SQL, and the `query_test` seam tripwires. Each export
carries a comment naming who pins it.

### Section selection (#7174)

`sections.go` owns the trace response's size bound. `SectionNames` lists the
selectable families; `SectionSelection.Validate` rejects unknown values
(wrapping `ErrInvalidSectionSelection`); `ApplySectionSelection` runs after
`BuildDeploymentTraceResponse`, so counts, the story, and overviews still
read the full lists. Under `EvidenceDetailHandles` with no sections, primary
families become handle rows (one key table, `traceSections`) and the derived
families are omitted. Every non-full family is reported in `section_detail`
and returned for `truth.omissions`. The HTTP default is full; the MCP adapter
defaults to handles. Measurements are in
(#7174).

## Dependencies

The package imports the Go standard library, `querycontract`, and
`testutil` in tests only. It must not import the query root, `impact`,
or graph drivers.

## Telemetry

This package emits no metrics, spans, or logs. Handlers retain their
existing telemetry.

## Performance

Helpers here run per-request response shaping, not hot row loops; shared
`querycontract` decoders inline away. No benchmark delta is claimed because
there is no runtime delta to measure.

## Gotchas / invariants

- SQL query-text consts pinned by staying tests are exported with the
  lowercase name kept as an alias, so same-package callers are untouched.
- The live-evidence store dispatches per anchor kind; keep predicate
  ownership with the filter type.
- `RepositoryAccessFilter` values must be derived from the request's
  `AuthContext`, never hand-built to widen access.
- `ResolvedImpactAnchor.Pattern` and `AnchorValue` are one contract: bind
  `AnchorValue()` to the id parameter `Pattern` names, never `ID`. Labels
  keyed by a `uid` uniqueness constraint (`CloudResource`, `ContainerImage`,
  `TerraformStateResource`, `TerraformResource`, `TerraformModule`,
  `TerraformOutput`, `KubernetesWorkload`, `DataAsset`, `DNSRecord`) anchor
  on `{uid: ...}` and bind the `uid` when present (#12428, #12461). `id`-keyed
  labels (`Repository`, `Workload`, `WorkloadInstance`, `Platform`, `Endpoint`,
  `CloudAction`, `EvidenceArtifact`) keep `{id: ...}`. `impactAnchorResolveUnion`
  seeks only schema-indexed label properties (plus `Repository.name`) and bounds
  each UNION branch before merging.

## Verification

From `go/`, run `go test ./internal/query/... ./internal/mcp/... -count=1`,
`go test ./internal/queryplan/ -count=1`, `go build ./...`, and
`go vet ./...`. From the repository root, run
`scripts/verify-package-docs.sh` and the B-7 golden-corpus proof selected by
the parent package instructions.

## Related docs

- [Source layout](../../../../docs/public/reference/source-layout.md)
- [HTTP API](../../../../docs/public/reference/http-api.md)

The live pod-template evidence store also accepts `db.Queryer` through
`NewPostgresKubernetesPodTemplateStoreWithReadStore`. Tracking-id and declared
object existence and list reads share that guarded reader. The existing
constructor retains `database/sql` callers and the same SQL and scope bounds.
Declared-object reads (`live_evidence_store_declared.go`, #12920) query active
`kubernetes_live_objects_current` rows (migration 466) filtered by
`workload_id <> ''` (the exclusive `buildPodTemplate` marker),
`group_version_resource`, `namespace`, `name`, optional `image_refs && $5::text[]`
overlap, and active-generation fencing (`ingestion_scopes` +
`scope_generations`), touching columns `cluster_id`, `object_id`, `scope_id`,
`generation_id`, `namespace`, `group_version_resource`, `name`,
`ready_replicas`, `image_refs`, and `workload_id`. ArgoCD tracking-id reads
(`live_evidence_store.go`) remain on `fact_records` because
`kubernetes_live_objects_current` intentionally forbids object annotations.

The ECS read-side store accepts the same guarded `db.Queryer`. It starts from
one exact service ARN bound to the traced workload by graph evidence or an
own-repository literal ECS service declaration in a single-workload repo,
requires a current authorized service fact, then reads same-generation running
tasks by cluster ARN and service group. A separate same-generation active
`aws_image_reference` read corroborates container digests. Missing or ambiguous
service identity and incomplete task enumeration omit the runtime count rather
than turning an unknown into zero. The count never materializes
`WorkloadInstance` nodes.
