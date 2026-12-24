# Runtime Admin API

Use this page for the service-local HTTP surface mounted by long-running Go
runtimes. This is separate from the public `/api/v0` query API and separate
from public API admin routes under `/api/v0/admin/*`.

The checked-in OpenAPI contract for this surface is
`docs/openapi/runtime-admin-v1.yaml`. The Go implementation lives in
`go/internal/runtime` and `go/internal/status`.

## Mounted Endpoints

Every runtime that uses the shared admin mux exposes:

- `GET` and `HEAD /healthz`
- `GET` and `HEAD /readyz`

When configured with a status handler, it exposes:

- `GET` and `HEAD /admin/status`

When configured with a metrics handler, it exposes:

- `GET` and `HEAD /metrics`

When configured with the recovery handler, it exposes:

- `POST /admin/replay`
- `POST /admin/refinalize`
- `POST /admin/replay-collector-generations`

When configured with the legacy workload retirement handler (the reducer only),
it exposes:

- `POST /admin/retire-legacy-workloads`

Unsupported verbs return `405 Method Not Allowed` with `Allow: GET, HEAD` for
probe and status endpoints, or `Allow: POST` for recovery endpoints and the
retirement endpoint.

## Current Runtime Shape

The shared admin surface is used by long-running runtimes such as API, MCP
server, ingester, reducer, and claim-driven collectors. `bootstrap-index` is a
one-shot helper and does not mount this runtime-local admin surface.

The public API admin surface remains under `/api/v0/admin/*` and is described
by `/api/v0/openapi.json`, not by this page.

## Public Admin Dead-Letter Read

The public query API exposes a first-class dead-letter list so operators and
component-extension authors do not need hand-written SQL against
`fact_work_items`:

- `POST /api/v0/admin/dead-letters/query`
- MCP mirror: `list_dead_letter_work_items`

The request requires both `limit` (`1` to `500`) and `timeout_ms` (`1` to
`30000`). Optional filters are `failure_class`, `domain`, `scope_id`,
`collector_kind`, `updated_after`, and `updated_before`. Time filters are
RFC3339 and apply to `fact_work_items.updated_at`. Results are ordered
deterministically by `updated_at DESC, work_item_id ASC` and return
`truncated=true` when more rows matched than the requested limit.

Scoped component-extension tokens are restricted to their granted repository or
scope IDs before rows are read. The response includes work item IDs, scope IDs,
generation IDs, stage, domain, collector kind, failure class, attempt count,
and timestamps for the caller's visible rows, but it does not expose raw
failure messages or fact payloads.

Runbook: find dead letters with `POST /api/v0/admin/dead-letters/query` or
`list_dead_letter_work_items`, group by `failure_class`, fix the root cause, then
use targeted `/api/v0/admin/replay` only for rows whose class is safe to replay.

## Public Admin Input-Invalid-Fact Quarantine Read

Issue #4630 adds a durable per-fact quarantine read surface. When the reducer
decodes a typed fact payload and finds a required field missing or null, it
skips that one fact (the rest of the batch still projects), records a visible
`eshu_dp_reducer_input_invalid_facts_total` counter increment plus a structured
error log, and best-effort persists a durable row to
`reducer_input_invalid_facts` so an operator can query it after the fact
instead of only seeing an aggregate rate or a single log line:

- `POST /api/v0/admin/input-invalid-facts/query`
- MCP mirror: `list_reducer_input_invalid_facts`

The request requires `scope_id`, `generation_id`, `limit` (`1` to `500`), and
`timeout_ms` (`1` to `30000`). Optional filters are `domain` and `fact_kind`.
Results are ordered deterministically by
`decided_at DESC, fact_id ASC, missing_field ASC` and return `truncated=true`
when more rows matched than the requested limit.

Scoped component-extension tokens are restricted to their granted repository or
scope IDs before rows are read. The response includes `fact_id`, `fact_kind`,
`missing_field`, `failure_class`, `domain`, `scope_id`, `generation_id`, and
`decided_at` for the caller's visible rows — never the raw fact payload.

The durable write is best-effort and idempotent: a write failure is logged and
counted (`eshu_dp_reducer_input_invalid_fact_write_errors_total`) but never
fails the owning reducer intent, and replaying the same quarantine (a retried
intent, or a re-projected generation) converges on one row per
`(scope_id, generation_id, fact_id, missing_field)` rather than duplicating it.
"Recompute on demand" for this surface means reading these persisted rows,
populated during the reduction that quarantined them — re-driving requires
re-running the collector/reducer after the collector defect is fixed, not a
live re-decode in the query path.

## Probe Responses

`/healthz` and `/readyz` return text:

```text
service=<service> probe=<healthz|readyz> status=ok
```

Failed checks return HTTP 503 with `status=error` and the check error in the
body. `HEAD` returns only headers and status.

## Status Response

`/admin/status` supports:

- `format=text`
- `format=json`
- `Accept: application/json` when `format` is omitted

`HEAD /admin/status` follows the same format-selection rules and returns no
body.

A failed status read answers `500` with the fixed body `load status report
failed`; a failed render answers `500` with `render status report failed`. The
body never carries the backend error text, which can quote SQL, hosts, or
connection strings: read it from the runtime log, or from the request span
where the handler is wrapped by `otelhttp` (the API binary today; other
runtimes have the log only). A caller
that cancels its own request gets `499`, which is not a server fault. A failed
status read on `/metrics` answers `500` with `load runtime metrics failed` and
the same `499` rule; the composite `/metrics` handler folds a failed status
read into `eshu_runtime_status_snapshot_available 0` and still answers `200`.

The JSON report is rendered by `go/internal/status.RenderJSON` (documented as
`StatusReport` in `docs/openapi/runtime-admin-v1.yaml`) and includes or may
include:

- `version`
- `as_of`
- `health`
- `coordinator`
- `collector_runtimes`
- `collector_promotion_proofs`
- `flow`
- `queue`
- `latest_failure`
- `retry_policies`
- `registry_collectors`
- `aws_cloud_scans`
- `aws_freshness`
- `infra_inventory`: the infra read model (#6793). `state` is
  `not_installed`, `fenced`, or `ready` (`backfilling` is retired after #12922
  replaced the one-shot backfill with migration 540's upgrade fence), plus
  `marker_present`, `dirty_repos`, `oldest_dirty_age`, and
  `oldest_dirty_age_seconds`. When the state is not `ready`,
  `reads_served_from_graph_because` says why unscoped infra aggregate reads
  are on the graph.
- `vulnerability_sources`
- `semantic_extraction`
- `answer_narration`
- `active_work_source`
- `collector_generation_dead_letters`
- `supply_chain_stuck_partials`
- `aws_cloud_scans_truncated`
- `aws_cloud_scan_limit`
- `scope_activity`
- `generation_history`
- `generation_transitions`
- `scopes`
- `generations`
- `repository_selection`
- `stages`
- `domains`
- `domain_backlogs_truncated`
- `domain_backlogs_limit`
- `queue_blockages`
- `terraform_state`
- `terraform_state_source`
- `coordinator_source`

`collector_runtimes` is a derived, additive view over coordinator registration,
direct collector status evidence, and active persisted source, reducer, or
clean zero-fact scan (`clean_scan`) evidence. It classifies rows as
`coordinator_managed`, `direct_mode`, `disabled`, `unregistered`, or
`profile_gated` when a profile gate emits an explicit status row. Rows include
the collector instance ID, kind, runtime mode, coordinator registration flag,
evidence sources, bounded `source_systems`, health label, and timestamps when
available. Source-specific documentation collectors preserve the neutral
`collector_kind=documentation` fact model while exposing identities such as
`source_systems=["confluence"]` for operator readback.

For a vulnerability intelligence instance, the health label comes from its
`vulnerability_sources` rows. A failed row reads `degraded` and a partial run
reads `partial`. A succeeded row reads `observed` only while its
`freshness_state` is fresh. A succeeded row whose `freshness_state` is
`stale`, meaning its last success is outside the 14-day freshness window,
reads `stale`: the run completed, but its evidence is too old to trust. Health
ranks `degraded` above `stale` above `partial` above `observed`, and the
instance takes its worst row. A `stale` instance's promotion proof reads
`stale` with the blocker "vulnerability source stale: last success outside the
source freshness window", and readiness recommends re-running the collector.
That holds for a running writer that records a stale source and for a stopped
writer whose sources aged out. The health order matches the promotion severity
order, so a stale row combined with a partial row never lowers the instance
below `stale`. An acknowledged terminal failure is checked before staleness in
the promotion proof, so that instance's promotion reads `partial` with the
acknowledged failure named, while its health label keeps the higher of
`partial` and its other evidence (`stale` or `degraded`). That lowers the
promotion severity from `stale` to `partial` for that one combination, by
design: the acknowledged failure is the likely cause of the staleness. The
status read lists no source rows for a disabled or deactivated instance, so
staleness never changes its health: its health, category and promotion read
`disabled`.

Queue and domain age fields include both human-readable duration strings and
seconds values, such as `oldest_outstanding_age_seconds` and
`oldest_age_seconds`.

`collector_generation_dead_letters` reports collector commit failures that
happened before normal projector work items existed. It includes
`dead_letter`, `replay_requested`, `replay_attempts`,
`oldest_dead_letter_age`, and `oldest_dead_letter_age_seconds` for unresolved
rows. It does not include fact payloads, repository names, local paths,
credential handles, or provider response bodies.

`supply_chain_stuck_partials` lists scopes whose last recorded supply-chain
impact pass ended partial, so the scope keeps serving stale findings. Each
row carries `scope_id`, the identity-affecting `causes`
(`active_expansion_rounds`, `evidence_budget`, `manifest_refused`), and
`partial_since`, when the scope first became continuously partial. A scope
partial for 24 hours or more degrades status health with one reason per
scope naming the scope, the stuck age, and the cause; a later full complete pass
clears the row (a scoped complete leaves the state untouched). The state is durable per-scope pass state maintained by the
reducer write transaction, not the process-local headroom gauges. It does
not include finding payloads, repository names, or credential handles.

`coordinator.collector_backpressure` reports bounded claim-aware collector
pressure by collector kind, collector instance, and source system. It includes
pending, claimed, retrying, terminal, expired, active-claim, overdue-claim, and
collector-generation dead-letter counts plus oldest pending, retry, and claim
ages. Failure classes are aggregate counts only. It does not include provider
URLs, scope ids, generation ids, source locators, credential handles, resource
identifiers, payload excerpts, or raw failure messages.

On the public `/api/v0/index-status` surface, the coordinator
`collector_instances`, `collector_backpressure`, and `source_pacing` arrays are
each capped at 200 rows in a stable sort order (`collector_instances_truncated`,
`collector_backpressure_truncated`, `source_pacing_truncated`),
`terraform_state.recent_warnings` is capped at 200 rows across locators
(`recent_warnings_truncated`), and `collector_families` on the operator control
plane caps collector kinds missing from the readiness catalog at 64
(`collector_families_truncated`). On the runtime-local `GET /admin/status`
surface, `aws_cloud_scans_truncated`/`aws_cloud_scan_limit` and
`domain_backlogs_truncated`/`domain_backlogs_limit` report capped sections, and
`health.reasons` names at most 10 stuck supply-chain impact scopes before
adding one `and N more` reason.

`vulnerability_sources` lists durable OSV, NVD, KEV, EPSS, or derived source
target state when the vulnerability intelligence collector has attempted a
target. Each row carries last attempt/success timestamps, next retry, last
error class, freshness state, terminal status, result count, warning count, and
the bounded collection window. A stored `fresh` row reports `stale` when its
last success is missing or older than the 14-day freshness window at the
snapshot's as-of time, so a stopped collector does not keep reading as
current. Rows of a disabled or deactivated collector instance are not listed.

`semantic_extraction` reports optional LLM-assisted semantic extraction status.
When no provider is configured it returns `state=unavailable`,
`reason=provider_not_configured`, and both documentation observations and code
hints disabled. This status is informational and does not mark health or
readiness unhealthy; deterministic collectors, parser output, reducer
projection, API reads, MCP tools, and docs verification remain unaffected.
For the full no-provider, provider-profile, policy, and security model, see
[Semantic Enrichment Posture](semantic-enrichment-posture.md).

When `ESHU_SEMANTIC_PROVIDER_PROFILES_JSON` defines hosted provider profiles,
the same section includes `provider_profiles[]` with redacted profile id,
provider kind, model id, endpoint profile id, credential source kind, source
classes, credential/source-policy booleans, and profile state. Credential source
handles and raw keys are never rendered. Provider traffic, credential loading,
prompt retention, and provider response retention remain out of scope for this
status surface; source policy must enable a profile's source class before
documentation observations or code hints report enabled.

`terraform_state` carries bounded Terraform-state status. `last_serials` and
`recent_warnings` remain bounded admin evidence; recent warning rows include
public-safe `source_handle` and `safe_locator_hash` fields for source-level
triage. `warning_summary` groups recent warnings by `warning_kind`, `reason`,
public `scope_class`, and `count` so release gates can reason about
missing-state patterns without reading raw facts.

## Recovery Routes

`POST /admin/replay` replays failed projector or reducer work through the Go
recovery handler. The request accepts `stage`, `scope_ids`, `failure_class`,
and `limit`. The response includes `status`, `stage`, `replayed`,
`work_item_ids`, and `skipped_superseded_generation`. That count is the
projector rows matching the filter that were left `dead_letter` or `failed`
because their scope generation is superseded (#7130), counted on every replay
call. Replaying one would re-project the retired generation's graph and content
over the published one, so the replay and the dead-letter backlog count both
exclude them. A replayed projector row gets the retries a new row gets: the
replay keeps `attempt_count`, sets `replay_attempt_baseline` to it, and resets
`admission_wait_attempts` (#11182, see
[Admin Replay Retry Allowance](http-api/admin-replay-retry-allowance.md)).

`POST /admin/retire-legacy-workloads` lists or retires the name-only `Workload`
nodes (`workload:<name>`) that the repository-scoped identity change left behind
(#8795). The body is `{"dry_run": true|false, "limit": <1-100>, "ids": [...],
"reason": "..."}`. `dry_run` is required, and `reason` is required when it is
false. A dry run only reads. The response carries `dry_run`, `candidates[]`
(`id`, `twin_id`, `repo_id`, `name`, `relationships` by type, `eligible`,
`blocked_reason` of `has_instances`, `no_twin`, or `relationships`), `eligible`,
`blocked`, `deleted`, and `truncated`. Execute deletes at most `limit` eligible
nodes in one transaction whose statement takes each node's lock and then
re-checks every retirement clause, so it never trusts the dry run. It does not
see a writer that touches neither the node nor its relationships while it runs
(for example an instance naming the node only by its `workload_id` property), so
run execute in a quiet window against one reducer pod; the runbook states the
exact guarantee. Execute is irreversible. A bad body answers `400`, a rejected
request `422`, a dry run or execute on a backend other than Neo4j `501`, an
execute on a reducer with no graph writer wired `503`, and a server fault `500`
with a fixed message. The route is unauthenticated like the rest of this
surface. See the [leftover retirement
runbook](https://github.com/eshu-hq/eshu/blob/main/docs/internal/runbooks/legacy-workload-retirement-runbook.md).

`POST /admin/refinalize` re-enqueues projector work for `scope_ids`. The
response includes `status`, `enqueued`, and `scope_ids`, plus
`reducer_work_deleted`, `shared_intents_reopened`,
`readiness_phases_cleared`, `generations_retired`, and
`shared_projection_acceptance_cleared`, plus `skipped_scopes`
(`total`, `by_reason`, `sample_scope_ids`) for any named scope it considered but
did not re-enqueue. An active scope is re-enqueued through its active generation
and a failed scope through its newest failed generation.

The response also carries `delta_active_scopes` (`total`, `by_outcome`,
`sample_scope_ids`, `detail`; always present, #7797). It lists re-enqueued
scopes whose generation is a delta. A delta carries only the files that changed
since its baseline, so after a graph wipe those scopes stay incomplete until a
full generation activates. For each git default-branch scope (outcome
`reindex_requested`) the refinalize records a per-repository reindex watermark
in the same transaction. A git ingester's scheduled selection forces a full
re-parse when it next syncs the repository, at most
`ESHU_REPO_RECONCILE_MAX_PER_CYCLE` per cycle and later while an in-flight or
recently failed full holds the scope; a webhook-only ingester forces it only
when a webhook triggers that repository. A git ref scope or another collector's scope gets outcome
`reindex_unsupported` and no reindex request: a pinned ref gets a full snapshot
from the next scheduled sync cycle, and another collector's scope needs a full
collection from that collector.
`reindex_requests_written` (`count`, up to 10 `scope_ids`; always present)
names the watermarks written. See
[Rebuild the graph from facts](../operate/graph-rebuild-from-facts.md#delta-active-scopes).

Those five counts are not bookkeeping. Re-enqueueing a scope's projector work
alone rebuilds only what the projector owns; the reducer domains behind it stay
deduplicated against their existing `succeeded` rows and never re-run. So a
refinalize also clears that dedup state for exactly the generations it
re-projects: it deletes the succeeded reducer work items, reopens the scope's
completed shared projection intents, drops its graph projection phase rows so
the readiness gates re-arm, supersedes its active relationship generations
so the re-projection never consumes the prior wave's resolved rows as current
truth, and clears the shared projection acceptance rows pointing at the
refinalized generations so the repo_dependency lane cannot project edges for
them from a pre-wipe watermark (#7673). Claimed and running work is left alone, as are
`dead_letter` and `failed` rows, which belong to `POST /admin/replay`.

This route has no all-scopes mode, and that is deliberate. The routes on this
page carry no authentication of their own — they are protected by not exposing
the admin port — so an unscoped re-projection of the whole deployment would be
one unauthenticated request away for anyone who reached that port. The
whole-deployment rebuild used in disaster recovery lives on the authenticated
API instead, as `POST /api/v0/admin/recover-generations` with `all_scopes`,
where it needs an admin token and leaves a row in the `admin_replay_requests`
ledger. See
[Rebuild the graph from facts](../operate/graph-rebuild-from-facts.md).

`POST /admin/replay-collector-generations` marks collector generation commit
failures for source-level replay. The request accepts required
`collector_kind`, optional `scope_ids`, optional `failure_class`, and `limit`.
The response includes `status`, `replayed`, and `generation_ids`. This route
does not reconstruct a consumed fact stream; it records a bounded replay request
after the underlying commit failure has been fixed. A later successful commit
for the same source scope marks unresolved rows `replayed`.

All three recovery routes decode their request body against a closed field
set: an unknown field answers 400 naming the field, and trailing data after
the request object answers 400.

Recovery routes are mounted only when the runtime is explicitly configured
with `WithRecoveryHandler`.

## Ownership

New runtimes should reuse the shared mux instead of creating bespoke probes or
status endpoints:

- `go/internal/runtime/admin.go`
- `go/internal/runtime/status_server.go`
- `go/internal/runtime/http_server.go`
- `go/internal/runtime/recovery_handler.go`
- `go/internal/status/sdk_alias.go` (aliases `github.com/eshu-hq/eshu-sdk/runtimecontract/status`)

Runtime metrics are documented in [Telemetry Metrics](telemetry/metrics.md).
