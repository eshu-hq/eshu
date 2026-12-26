# Selector And Read Failures

This page covers how query, status, evidence, inventory, search, and admin
routes answer failed selector lookups, backend read failures, client cancels,
and selector/ref conflicts. Reader-fence `503` and graph-read `503`/`504`
verdicts build on
[PostgreSQL reader fence failures](../http-api.md#postgresql-reader-fence-failures).
Auth and identity route failures live in
[Dashboard browser sessions](dashboard-sessions.md#auth-and-session-route-failures).

## Shared failure contract and client cancels

Every route family below answers a failed store, graph, or build step with a
fixed message for that step, never with backend error text (which can quote
SQL, Cypher, relation names, hosts, or credentials):

- **Server fault (`500`):** fixed message; backend error is recorded on the
  handler or request span as an `exception` event with span status Error.
- **Transient backend/reader verdict (`503`/`504`):** stale or timed-out
  guarded PostgreSQL reader and graph outages answer retryable `503`
  `backend_unavailable` with `Retry-After` (naming the route's capability key
  in `error.capability` where registered); graph read deadlines answer `504`.
- **Configuration `503` (no `Retry-After`):** unwired store, reader, graph
  backend, recovery handler, checkpoint source, or sealing key.
- **Client cancels (`499`):** a caller that cancels its own
  request (`context.Canceled` on a canceled request context; an inner-context
  cancel on a live request stays `500`) receives `499` with the same fixed
  message, Unset span status, and an `eshu.request.client_canceled` event
  (never documented in OpenAPI; see
  [Failed and canceled query reads](../telemetry/traces.md#failed-and-canceled-query-reads)).
  Applies across selector lookups, post-selector reads, `GET /api/v0/capabilities`
  (`capability catalog unavailable`), and every route family below. Query guard
  tests reject direct `500`/`502`/`504`/`408` writes and `err.Error()` bodies
  in statically resolved writers (indirect function/interface values, locals
  not ending in `err`/`Err`, `1xx`–`3xx` literals, and raw `w.Write`/`Encode`
  fall outside the static AST guard).

## Selector lookup and domain read failures

- **Repository selector lookups:** shared selector helper routes
  (package-registry, service-catalog, CI/CD, advisory-evidence, container-image,
  SBOM, impact, security-alert), `/api/v0/code/*`, `/api/v0/entities/resolve`,
  service `story`/`intelligence-report`/`investigations`,
  `/api/v0/repositories/{repo_id}/*`, `POST /api/v0/iac/dead`, and
  `/api/v0/content/*` answer non-verdict lookup failures with `500`
  `repository selector lookup failed` (stats keeps `504` on its 2s route
  budget). Unmatched selectors stay `404` (`400` on `/api/v0/code/*` and
  `/api/v0/iac/dead`); ambiguous selectors answer `409` (`400` on `/code/*`).
- **Content and service routes:** content routes answer `content file read failed`,
  `content entity read failed`, `content file search failed`, or
  `content entity search failed`; stats answers `repository stats query failed`
  (`504` on 2s budget); coverage answers `repository coverage query failed`;
  service routes answer per-step messages (e.g. `service context query failed`,
  `service investigation enrichment failed`, `service story ci/cd evidence load failed`).
- **Repository routes and catalog:** `/api/v0/repositories*` and `/api/v0/catalog`
  answer per-step fixed messages (e.g. `repository list count query failed`,
  `catalog workload query failed`, `repository story semantic overview read failed`,
  `repository tree file list failed`, `repository file content read failed`,
  `repository freshness read failed`, `repository language inventory read failed`).
  Stats and story degrade non-fence coverage failures to partial `200` with
  fixed `content store coverage read failed` (fence = `503`, cancel = `499`);
  context degrades a content-summary fence to `200` (`repository_context_content_coverage_degraded`,
  cancel = `499` `repository context content coverage read failed`).
- **Platform impact (`POST /api/v0/impact/*`):** per-step fixed `500` messages
  (e.g. `entity map start resolution failed`, `dependency path ownership check failed`,
  `deployment trace k8s resource query failed`, `exposure path source read failed`).
  Code-evidence reads on `change-surface/investigate`, `pre-change`, and
  `developer-change-plan` keep `503` (`change surface code evidence read failed`);
  `/impact/contracts` unavailable graph answers `503` `graph backend is unavailable`.
- **IaC, AWS drift, and replatforming:** per-step fixed `500` messages on
  `/iac/*`, `/aws/runtime-drift/findings`, and `/replatforming/*` (e.g.
  `count unmanaged cloud resources failed`, `list AWS runtime drift findings failed`,
  `IaC resource graph read failed`, `read dead-IaC repository files failed`,
  `replatforming selector inventory failed`, `composed replatforming plan failed contract validation`).
- **Package registry and secrets/IAM:** per-step fixed `500` messages (e.g.
  `package registry package query failed`, `package dependency chain query failed`,
  `secrets/IAM posture gap query failed`, `secrets/IAM posture summary query failed`);
  scoped-access probe failures answer fixed `500` (e.g. `package registry package access check failed`),
  failing closed rather than returning empty pages.
- **Other read routes:** fixed `500` on `/ci-cd/run-correlations*`,
  `/codeowners/ownership` (`codeowners ownership graph read failed` /
  `resolve effective repository owner failed`), `/dependencies` (`dependency graph read failed`),
  `/freshness/*` (e.g. `list generation lifecycle failed`),
  `/incidents/{incident_id}/context` (`read incident context failed` /
  `incident context authorization failed`), `GET /api/v0/kubernetes/correlations`,
  `GET /api/v0/observability/coverage/correlations`,
  `GET /api/v0/service-catalog/correlations`, `GET /api/v0/work-items/evidence`,
  `GET /api/v0/metrics/timeseries` (`metrics query failed`, no `503`),
  `/terraform/config-state-drift/findings`, and `/cloud/inventory`
  (`cloud inventory readback failed`).
- **Code and entity routes:** fixed `500` on `/api/v0/code/*` and entity/workload/service
  routes (e.g. `call chain graph read failed`, `complexity ranking read failed`,
  `divergence report read failed`, `entity resolve query failed`,
  `workload context query failed`, `read-only Cypher query failed`,
  `visualization graph query failed`, `code-flow read failed` with `499` on cancel
  instead of `408`, `call chain endpoint resolution failed`, `language query failed`).
  Readiness `503`s carry fixed text without `Retry-After` (e.g.
  `content substring indexes are not ready`, `global entity-name content index is unavailable`,
  `symbol lookup backend is unavailable`, `content relationship builder not configured`).
- **Supply-chain query routes:** fixed `500` per step (e.g.
  `supply-chain impact findings read failed`, `supply-chain impact runtime context probe failed`,
  `advisory catalog read failed`, `security alert reconciliation count read failed`);
  client cancels return `499` and log INFO `supply_chain_query.stage_canceled`
  instead of ERROR `stage_failed`.

## Client cancels

See [Shared failure contract and client cancels](#shared-failure-contract-and-client-cancels)
above.

## Repository selector ambiguity

A repository selector matching multiple granted repositories answers `409` with
`error.code=ambiguous` (filtered by caller grant first; `truncated: false`).
Each `candidates[]` object carries canonical `repo_id` plus optional `repo_name`
and `match_basis` (`id`, `name`, `path`, `local_path`, `remote_url`,
`repo_slug`). Envelope responses place the packet under `error.details`;
non-envelope responses include `status`, `selector`, `candidates`, `truncated`,
`code`, `error`, and `detail` at top level. `/api/v0/code/*` keeps its `400`
mapping.

## Repository ref conflicts

`GET /api/v0/repositories/{repo_id}/tree` and `.../content` with `?ref=` answer
`404 ref not found` for unknown refs, or `409` when unservable (recording
`eshu.repository.ref_conflict` on the span; omit `ref` to read the indexed
snapshot):

| Code | Meaning |
| --- | --- |
| `ref_not_indexed` | Captured branch, tag, or head SHA differs from `indexed_ref` (includes `requested_ref_head_sha`). |
| `ref_metadata_unavailable` | Repository has no captured source refs to verify `requested_ref`. |

## Service story ambiguity

`GET /api/v0/services/{service_name}/story`, `.../intelligence-report`, and
`GET /api/v0/investigations/services/{service_name}` answer `409`
`error.code=ambiguous` when multiple workloads match (`repo` separates only
across repositories; `service_id` disambiguates within one). Each candidate in
`error.details.candidates` carries `service_id`, `service_name`, `kind`,
`repo_id`, `repo_name`, `environment`, `match_basis`, and
`next_selector: {"argument": "service_id", "value": "<id>"}`. Leftover
name-only `workload:<name>` nodes carry `legacy_id: true`; choose a scoped
candidate and retire leftovers via the
[retirement runbook](https://github.com/eshu-hq/eshu/blob/main/docs/internal/runbooks/legacy-workload-retirement-runbook.md).

## Status and evidence route failures

Status, evidence, and investigation packet routes map guarded-reader verdicts
to retryable `503` with `Retry-After` and `error.capability` (`operations.pipeline_status`,
`operations.collector_status`, `operations.ingester_status`,
`operations.index_status`, `operations.hosted_readiness_status`,
`operations.freshness_causality_status`, `operations.collector_readiness_status`,
`operations.evidence_bundle_live`, `audit.events.list`, `audit.summary.read`),
and unwired stores to `503` without `Retry-After` (e.g. `status reader not configured`,
`graph backend not configured`, `admin audit reader is unavailable`). Internal
snapshot-read deadlines return `503` if expired during reader setup, else `500`.

| Route and failed step | Fixed message |
| --- | --- |
| `GET /api/v0/status/pipeline` — snapshot | `pipeline status read failed` |
| `GET /api/v0/status/collectors`, `/collectors` — snapshot | `collector status read failed` |
| `GET /api/v0/status/ingesters/{ingester}`, `/ingesters/{ingester}` — snapshot | `ingester status read failed` |
| `GET /api/v0/status/index`, `/index-status` — unscoped snapshot | `index status read failed` |
| `GET /api/v0/status/index`, `/index-status` — unscoped graph repo count | `index status repository count failed` |
| `GET /api/v0/status/index`, `/index-status` — scoped graph repo count | `scoped index status repository count failed` |
| `GET /api/v0/status/hosted-readiness` — snapshot | `hosted readiness status read failed` |
| `GET /api/v0/status/freshness-causality` — snapshot | `freshness causality status read failed` |
| `GET /api/v0/status/collector-readiness`, `/collector-readiness` — snapshot | `collector readiness status read failed` |
| `GET /api/v0/status/semantic-extraction` — snapshot | `semantic extraction status read failed` |
| `GET /api/v0/status/operations` — snapshot / live-activity | `operations status read failed` / `operations live activity read failed` |
| `GET /api/v0/status/governance` — snapshot / audit summary | `governance status read failed` / `governance audit summary read failed` |
| `GET /api/v0/status/answer-narration` — snapshot | `answer narration status read failed` |
| `GET /api/v0/evidence/bundle` — snapshot / validation | `live evidence bundle status read failed` / `live evidence bundle composition failed` |
| `GET /api/v0/evidence/relationships/{resolved_id}` — evidence read | `relationship evidence read failed` |
| `POST /api/v0/evidence/citations` — file / entity content read | `evidence citation file read failed` / `evidence citation entity read failed` |
| `GET /api/v0/investigations/deployable-unit/packet` — decision / build / refusal | `deployable-unit packet admission decision read failed` / `... packet build failed` / `... refusal packet build failed` |
| `GET /api/v0/investigations/drift/packet` — readback / build / refusal | `drift packet readback failed` / `drift packet build failed` / `drift refusal packet build failed` |
| `GET /api/v0/investigations/supply-chain/impact/packet` — build / refusal | `supply-chain impact packet build failed` / `supply-chain impact refusal packet build failed` |
| `GET /api/v0/auth/admin/audit/events`, `/audit/summary` — audit read | `failed to list audit events` / `failed to summarize audit events` |

## Infra and inventory route failures

`GET /api/v0/status/operator-control-plane` names
`operations.operator_control_plane_status` on reader verdicts. Infra aggregate
read-model leg failures fall back to the graph (readiness-check fence still
returns `503`). Parity, decode, continuation-seal, and embedded-inventory
errors answer `500` with no store read.

| Route and failed step | Fixed message |
| --- | --- |
| `POST /api/v0/infra/resources/search`, `/infra/relationships` | `infra resource search failed` / `infra relationships read failed` |
| `GET /api/v0/ecosystem/overview`, `/ecosystem/dependency-graph` | `ecosystem overview read failed` / `ecosystem dependency graph read failed` |
| `POST /api/v0/ecosystem/graph-summary` — ecosystem / repository | `graph summary ecosystem read failed` / `graph summary repository read failed` |
| `GET /api/v0/infra/resources/count`, `/inventory` | `infra resource count failed` / `infra resource inventory read failed` |
| `GET /api/v0/cloud/resources` — ledger / graph / parity | `cloud resource page selection failed` / `cloud resource graph hydration failed` / `cloud resource graph projection is inconsistent` |
| `POST /api/v0/relationships/catalog`, `/relationships/edges` | `relationships catalog read failed` / `relationship edges read failed` |
| `GET /api/v0/graph/entities` — count / decode / list | `graph entity kind count read failed` / `... decode failed` / `graph entity list read failed` |
| `GET /api/v0/images`, `/images/tag-history` — graph / seal | `container image list read failed` / `container image tag history read failed` / `query failed: the tag-history continuation could not be sealed` |
| `GET /api/v0/evidence/admission-decisions` — decision / evidence | `admission decision read failed` / `admission decision evidence read failed` |
| `POST /api/v0/cloud/runtime-drift/findings` | `cloud runtime drift readback failed` |
| `GET /api/v0/status/operator-control-plane` | `operator control plane status read failed` |
| `GET /api/v0/surface-inventory` | `surface inventory unavailable` |

## Compare and semantic search failures

`POST /api/v0/compare/environments` (`platform_impact.environment_compare`) and
`POST /api/v0/search/semantic` (`semantic_search.curated_retrieval`) map
reader verdicts to retryable `503` with `Retry-After` (compare also maps graph
deadlines to `504`, no config `503`), and other faults (including malformed
stored search results) to `500`/`499`:

| Route and failed step | Fixed message |
| --- | --- |
| `POST /api/v0/compare/environments` — workload / evidence / left / right | `environment comparison workload lookup failed` / `... service evidence read failed` / `... left environment snapshot read failed` / `... right environment snapshot read failed` |
| `POST /api/v0/search/semantic` — scope resolution / retrieval | `semantic search scope resolution failed` / `semantic search retrieval failed` |

Semantic search config `503`s (no `Retry-After`): `semantic search requires the persisted search index`
and `semantic mode requires an embedder`. Multiple active scopes for one
canonical repo answer `409` `semantic search repository scope is ambiguous`.

## Semantic evidence and documentation route failures

| Route | Capability | Fixed message |
| --- | --- | --- |
| `GET /api/v0/semantic/documentation-observations` | `semantic_evidence.documentation_observations.list` | `semantic evidence request failed` |
| `GET /api/v0/semantic/code-hints` | `semantic_evidence.code_hints.list` | `semantic evidence request failed` |
| `GET /api/v0/documentation/findings` | `documentation_findings.list` | `documentation evidence request failed` |
| `GET /api/v0/documentation/facts` | `documentation_facts.list` | `documentation evidence request failed` |
| `GET /api/v0/documentation/findings/{finding_id}/evidence-packet` | `documentation_evidence_packet.read` | `documentation evidence request failed` |
| `GET /api/v0/documentation/evidence-packets/{packet_id}/freshness` | `documentation_evidence_packet.freshness` | `documentation evidence request failed` |
| `GET /api/v0/documentation/findings/count` | `documentation_findings.aggregate` | `documentation evidence request failed` |
| `GET /api/v0/documentation/findings/inventory` | `documentation_findings.aggregate` | `documentation evidence request failed` |

Documentation `500`/`499` bodies include `error_code`, `message`, and
`correlation_id`; semantic evidence includes `capability`. Semantic routes
answer `501 documentation_read_model_unavailable` when no fact read model is
wired, and `501 unsupported_capability` on unsupported profiles; count/inventory
answer config `503` when the aggregate store is unwired.

**Ask SSE without a flusher:** `POST /api/v0/ask` with `Accept: text/event-stream`
answers `500` `{"error":"internal_error","detail":"streaming not supported by this server configuration"}`
before opening the stream (always `500`, never `499`, with span Error).

## Admin route failures

Every `/api/v0/admin/*` `POST` route runs a request-checkpoint step first
(failed checkpoint = retryable `503 database read unavailable` with `Retry-After`;
unwired checkpoint/store/recovery handler = `503` without `Retry-After`).
Bounded inspection reads (`dead-letters`, `input-invalid-facts`,
`changed-since/poisoned-links`) check reader verdicts (`503`) before route
`timeout_ms` (`504`) and `500`. `GET /api/v0/admin/delta-union/completeness`
(`operator.delta_union_completeness.check`) maps graph `503`/`504`, `500`
`delta-union completeness check failed`, and `499` (filter-cap refusals stay
`500` with narrow-filter text).

### Claim-fence busy responses

`POST /api/v0/admin/refinalize` and `POST /api/v0/admin/recover-generations`
answer `409` `blocked/claim_fence_busy` when the reducer claim fence stays busy
(on recover-generations, the transaction rolls back while the ledger stays
`in_progress` until a fresh key or 1h CAS expiry reclaim).

| Route and failed step | Capability / fixed message |
| --- | --- |
| `POST /api/v0/admin/work-items/query` | `operator.work_items.list` — `work-item query failed` |
| `POST /api/v0/admin/decisions/query` (decision / evidence) | `operator.decisions.list` / `operator.decision_evidence.list` — `projection decision query failed` / `projection decision evidence query failed` |
| `POST /api/v0/admin/replay-events/query` | `operator.replay_events.list` — `replay-event query failed` |
| `POST /api/v0/admin/dead-letters/query` | `operator.dead_letters.list` — `dead-letter query failed`; `504` `dead-letter query timed out` |
| `POST /api/v0/admin/input-invalid-facts/query` | `operator.reducer_input_invalid_facts.list` — `input-invalid-facts query failed`; `504` `input-invalid-facts query timed out` |
| `POST /api/v0/admin/changed-since/poisoned-links/query` | `operator.changed_since_poisoned_links.list` — `changed-since poisoned-links query failed`; `504` `changed-since poisoned-links query timed out` |
| `POST /api/v0/admin/refinalize` | `refinalize failed` |
| `POST /api/v0/admin/reindex` (fleet / repo selector / repo watermarks / claim / finalize) | `reindex request failed` / `repository reindex selector lookup failed` / `repository reindex request failed` / `reindex idempotency claim failed` / `reindex applied but recording its idempotency outcome failed` |
| `POST /api/v0/admin/recover-generations` (claim / re-enqueue / finalize) | `recover-generations idempotency claim failed` / `recover-generations failed` / `recover-generations applied but recording its idempotency outcome failed` |
| `POST /api/v0/admin/dead-letter` (claim / update / finalize) | `dead-letter idempotency claim failed` / `dead-letter request failed` / `dead-letter applied but recording its idempotency outcome failed` |
| `POST /api/v0/admin/skip` (scope / claim / update / finalize) | `skip scope resolution failed` / `skip idempotency claim failed` / `skip request failed` / `skip applied but recording its idempotency outcome failed` |
| `POST /api/v0/admin/backfill` (claim / insert / finalize; `404` unknown scope/gen) | `backfill idempotency claim failed` / `backfill request failed` / `backfill applied but recording its idempotency outcome failed` |
| `POST /api/v0/admin/backfill`, `/dead-letter`, `/skip`, `/reindex` (duplicate read) | `recorded idempotency outcome could not be read` |
| `POST /api/v0/admin/replay` (superseded / unsafe / claim / update / finalize) | `replay superseded-generation check failed` / `replay unsafe-target check failed` / `replay idempotency claim failed` / `replay failed` / `replay applied but recording its idempotency outcome failed` |
| `POST /api/v0/admin/repository-retirements` (selector / trigger) | `repository retirement selector lookup failed` / `repository retirement request failed` (`409`/`500` include per-repo `retirements[]` with `refused`/`failed`/`not_attempted`) |
| `POST /api/v0/admin/collector-failures/acknowledge`, `/acknowledgements/query` | `collector terminal failure acknowledgement failed` / `... idempotency claim failed` / `... acknowledged but recording its idempotency outcome failed` / `... acknowledgement query failed` |
| `POST /api/v0/admin/reopen` (scope / claim / tx / finalize) | `reopen scope resolution failed` / `reopen idempotency claim failed` / `reopen failed` / `reopen applied but recording its idempotency outcome failed` |

**`499` on admin mutations:** pre-write checks (replay/reopen checks, scope and
selector lookups) leave state and keys untouched. Transactional routes
(refinalize, recover-generations, reopen, keyed backfill) roll back unless
canceled during commit; single-statement routes (dead-letter, skip, keyless
backfill, reindex, standalone claims) and non-transactional replay updates can
commit partially and leave ledger keys `in_progress` (1h CAS reclaim on
reclaimable routes, never on keyed backfill). Post-commit finalize and accepted
audit run on an uncancelable 2s context (logging INFO
`admin_recovery.finalize_after_client_cancel`, never `499`; finalize failure
answers `500` with Error span and no accepted audit).
