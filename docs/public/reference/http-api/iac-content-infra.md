# HTTP IaC, Content, And Infra Routes

Use these routes for IaC cleanup candidates, AWS runtime drift, source/content
reads, shared-infrastructure tracing, impact analysis, and environment
comparison. The route list is verified against `go/internal/query`.

## Route Map

| Area | Routes |
| --- | --- |
| IaC inventory | `GET /api/v0/iac/resources` |
| IaC quality | `POST /api/v0/iac/dead` |
| AWS management and drift | `POST /api/v0/iac/unmanaged-resources`, `POST /api/v0/iac/management-status`, `POST /api/v0/iac/management-status/explain`, `POST /api/v0/iac/terraform-import-plan/candidates`, `POST /api/v0/aws/runtime-drift/findings` |
| Provider-neutral cloud runtime drift | `POST /api/v0/cloud/runtime-drift/findings` |
| Terraform drift and catalog | `POST /api/v0/terraform/config-state-drift/findings`, `GET /api/v0/terraform/providers`, `GET /api/v0/terraform/modules` ([catalog](terraform-catalog.md)) |
| Replatforming selectors | `GET /api/v0/replatforming/selectors` |
| Replatforming | `POST /api/v0/replatforming/plans` |
| Replatforming rollups | `POST /api/v0/replatforming/rollups` |
| Replatforming posture | `GET /api/v0/replatforming/posture`, `GET /api/v0/replatforming/rogue-resources` |
| Replatforming ownership packets | `POST /api/v0/replatforming/ownership-packets` |
| Content | `POST /api/v0/content/files/read`, `POST /api/v0/content/files/lines`, `POST /api/v0/content/entities/read`, `POST /api/v0/content/files/search`, `POST /api/v0/content/entities/search`, `POST /api/v0/content/php-config/search` |
| Infrastructure | `POST /api/v0/infra/resources/search`, `GET /api/v0/infra/resources/count` and `GET /api/v0/infra/resources/inventory` ([aggregates](infra-resource-aggregates.md)), `POST /api/v0/infra/relationships`, `GET /api/v0/ecosystem/overview`, `GET /api/v0/ecosystem/dependency-graph` ([dependency graph](ecosystem-dependency-graph.md)), `GET /api/v0/graph/entities`, `POST /api/v0/ecosystem/graph-summary`, `GET /api/v0/cloud/resources`, `GET /api/v0/cloud/resources/summary`, `GET /api/v0/cloud/inventory` |
| Impact | `POST /api/v0/impact/trace-resource-to-code`, `POST /api/v0/impact/explain-dependency-path`, and `POST /api/v0/impact/trace-exposure-path` (scoped tokens are filtered node by node; see [Scoped callers on the impact path routes](../http-api.md#scoped-callers-on-the-impact-path-routes)), `POST /api/v0/impact/blast-radius`, `POST /api/v0/impact/contracts`, `POST /api/v0/impact/change-surface`, `POST /api/v0/impact/change-surface/investigate`, `POST /api/v0/impact/pre-change`, `POST /api/v0/impact/developer-change-plan`, `POST /api/v0/impact/entity-map`, `POST /api/v0/impact/resource-investigation`, `POST /api/v0/compare/environments` |

OpenAPI remains canonical for full request and response schemas.

## IaC Inventory

`GET /api/v0/iac/resources` is a bounded, enveloped browse over the current
active-generation Terraform/IaC inventory. Postgres selects the current,
caller-authorized identities and the authoritative graph hydrates their display
fields. The handler rejects the page if graph identity, name, or generation no
longer agrees with the selected inventory rather than returning stale rows.

- `kind` selects the node label: `resource` (default, `TerraformResource`),
  `module` (`TerraformModule`, hydrating `source` and `version`), `data-source`
  (`TerraformDataSource`), `state-resource` (`TerraformStateResource` from
  active `terraform_state_resource` facts), or `backend` (`TerraformBackend`).
  `resource` stays config-declared `.tf` resources only; `state-resource` and
  `backend` browse their dedicated labels and include those kinds in `summary`
  when `include_facets=true`.
- `type` filters by Terraform resource type (e.g. `aws_iam_role`); for
  `data-source` it filters the data type. `provider` filters by provider (e.g.
  `aws`); provider is present only on canonical-sourced nodes, so a provider
  filter narrows to canonically attributed rows.
- `module` filters by module name. For resources and data sources it matches the
  `module."<name>".` address prefix; for modules it matches the module name
  exactly.
- `q` performs case-insensitive server search across name, source path, type, provider, module,
  canonical repository id, and kind over the current authorized inventory. `repository` filters
  by canonical repository id; when `kind=state-resource` falls back to graph ownership, the scan
  is bounded to `25 x 201` (`5,025` candidate rows) and sets `truncated: true` with `next_cursor`
  advancing past the last scanned candidate so callers can continue across the next scan window.
- `include_facets=true` adds authoritative current totals and bounded type, provider, module,
  and repository selectors (capped at 200 values per family with explicit truncation flags).
- `limit` is 1-200 (default 50). The list is keyset-paginated by `(name, id)`; when `truncated`
  is true, pass `next_cursor.after_name` and `next_cursor.after_id` as `after_name` and
  `after_id` to fetch the next page.

The endpoint requires the local-authoritative profile or higher; lower profiles
receive `501 unsupported_capability`. When the graph backend is not wired the
route returns `503`.

### IaC inventory performance and observability

Graph cleanup/rebuild cost: this change selects explicit read-time exclusion,
not a destructive graph rebuild. The retained 18,064 historical IaC nodes stay
available for retained-evidence workflows and add no cleanup work to ingestion;
the bounded request hydrates only its current candidate page. A future physical
retraction policy therefore remains independently measurable and reversible.

## Graph Entity Inventory

`GET /api/v0/graph/entities` backs the console Nodes page. Every response
includes exact stored-node counts for services, repositories, libraries,
container images, environments, cloud resources, identity/IAM, and networking.
Fixed totals may include historical records; `kind` adds a bounded visible page.
`q`, `limit`, and `offset` apply only to that page and do not change counts.
The console pages the list by `offset`, follows `next_offset` until `truncated`
is false, and reads `GET /api/v0/entities/{entity_id}/context` only after an
operator selects a row or enters/deep-links an entity ID.

The count phase makes one graph request containing eight scalar `CALL`
subqueries. Each subquery is anchored on one concrete label and returns one
named count column, including when that label is empty. A plain outer projection
returns the eight columns. The handler rejects missing, extra, malformed, or
negative columns, restores the catalog display order, and sums the total in Go.
This avoids both the former eight serial round trips and NornicDB's corrupt
grouped-literal and outer-aggregation paths. A selected facet adds one list
request using `limit + 1` to report `truncated`; an unfiltered request performs
no list read.

## Graph Summary Packet

`POST /api/v0/ecosystem/graph-summary` returns a bounded, summary-first graph
packet (MCP tool `get_graph_summary_packet`) for an agent-budget-aware overview
of a scope. Send an empty object `{}` for the ecosystem-wide packet, or set
`repo_id` for the repo-scoped packet.

- With `repo_id` the packet is repo-scoped and contains three sections:
  - `hot_entities`: the most-connected functions in the repo ranked by call
    degree (`incoming_calls + outgoing_calls`), using the same repo-anchored
    hub-function degree shape as `POST /api/v0/code/call-graph/metrics`. The list
    is always bounded by `limit` (default 10, range 1-100); `hot_entities` is the
    top-N slice and `hot_entities_truncated` is `true` when more matched.
  - `key_relationships`: a per-type count of `CALLS`, `IMPORTS`, `INHERITS`,
    `OVERRIDES`, and `REFERENCES` over the repo's contained entities. Each type
    is counted with its own bounded, repo-anchored count query (one
    `MATCH ... -[r:TYPE]->() RETURN count(r)` per type) rather than chained
    aggregation, mirroring the per-label portability rule used by the ecosystem
    overview.
  - `ecosystem_map`: repo-anchored structural counts (`file_count`,
    `workload_count`, `platform_count`, `dependency_count`) plus the bounded
    `languages` list, reusing the narrow repo-anchored count shapes from the
    repository context/story summaries.
- Without `repo_id` the response carries `scope: "ecosystem"`, only the bounded
  per-label ecosystem counts (`repo_count`, `workload_count`, `platform_count`,
  `instance_count` — the same single-label count shapes as
  `GET /api/v0/ecosystem/overview`), and a `note` explaining that hot-entity
  ranking and relationship counts require a `repo_id` scope. The handler never
  runs a whole-graph hot-entity degree scan.

Ordering is deterministic: hot entities sort by `total_degree DESC`, then
incoming, outgoing, file path, and function name. Counts are stable for a fixed
graph state. An empty or unmaterialized scope returns zeros (and an empty
`hot_entities` array), not an error. The endpoint requires the
local-authoritative profile or higher; lower profiles receive
`501 unsupported_capability`. When the graph backend is not wired the route
returns `503`. The truth envelope uses capability
`platform_impact.graph_summary_packet` with the hybrid truth basis.

## IaC Cleanup

`POST /api/v0/iac/dead` requires `repo_id` or `repo_ids`. When reducer
reachability rows exist, the response uses materialized reachability. Otherwise
it falls back to bounded content analysis over Terraform, Helm, Kustomize,
Ansible, and Docker Compose artifacts.

`limit` defaults to 100 and is capped at 500. Dynamic or variable-selected
references are returned as ambiguous only when `include_ambiguous=true`.

Each request is bounded:

- The request body is limited to 1 MiB. A larger body answers `400` with the
  `invalid JSON` detail.
- The request body is read whole, so trailing bytes after the JSON object
  count toward the 1 MiB limit.
- At most 10 repository selectors are accepted, counting `repo_id` and
  `repo_ids` together after trimming and deduplicating the strings. The limit
  counts selectors, not resolved repositories: 11 different aliases of one
  repository answer `400`. More answers `400` `repo_ids exceeds maximum`
  before any selector or content read.
- The content fallback loads at most 128 MiB of IaC file content per request,
  plus the one file that crosses that budget, which is held before the check.
  A scope that needs more answers `422` with no findings. The content budget
  never truncates: it fails the whole request instead of returning a partial
  result, because a partial file set would report used artifacts as dead.
  Narrow `repo_ids`, or wait for reducer-materialized reachability rows,
  which this budget does not apply to. The budget bounds one request's
  content load; it is not a limit on concurrent requests or on the
  analyzer's own memory.
- The content fallback lists at most 10,000 files per repository, in
  `relative_path` order, before filtering to IaC files. Like the content
  budget, this bound never truncates: if any repository in scope has more than
  10,000 indexed files, the fallback fails closed with `422` and no findings
  before reading file contents, instead of analyzing a partial file set that
  could report used artifacts as dead. Narrow `repo_ids` or wait for
  reducer-materialized reachability rows, which are not affected by this bound.

Scoped tokens and signed-in scoped browser sessions resolve every `repo_id`/
`repo_ids` selector against the caller's exact granted repositories and
ingestion scopes; a selector outside the grant fails with `400` before either
the reducer-materialized or content-derived read runs.

## AWS Management And Drift

AWS management routes read active reducer materialization. They do not mutate
cloud resources, run Terraform, or write Terraform state.

`/iac/unmanaged-resources` and `/aws/runtime-drift/findings` require
`scope_id` or `account_id`; `region`, `finding_kinds`, `limit`, and `offset`
narrow the page. `limit` defaults to 100 and is capped at 500.

Scoped tokens and signed-in scoped browser sessions see only findings whose
`scope_id` is in the caller's exact `allowed_scope_ids` AWS collector-scope
grant, on `/iac/unmanaged-resources`, `/iac/management-status`,
`/iac/management-status/explain`, and `/iac/terraform-import-plan/candidates`
alike. A scoped caller with repository grants but no AWS scope grant receives
a bounded empty/zero result without a store read, the same fail-closed
behavior `/replatforming/selectors` documents below; the requested `scope_id`
or `account_id` never bypasses the grant.

`/iac/management-status` and `/iac/management-status/explain` inspect one
resource. They require `scope_id` or `account_id` plus `arn` or `resource_id`.
For AWS, `resource_id` is an alias for the full ARN.

`/iac/terraform-import-plan/candidates` returns import blocks only for
safety-approved `cloud_only` findings in supported families. Ambiguous,
unknown, stale, state-only, security-review, and unsupported findings are
returned as refused candidates.

Supported families map an AWS finding to a Terraform resource type and a
deterministic import ID derived only from the finding ARN/`resource_id`:

| AWS family | Terraform type | Import ID |
| --- | --- | --- |
| `s3` | `aws_s3_bucket` | bucket name |
| `lambda` | `aws_lambda_function` | function name |
| `sns` | `aws_sns_topic` | topic ARN |
| `dynamodb` | `aws_dynamodb_table` | table name |
| `ecr` | `aws_ecr_repository` | repository name |
| `logs` | `aws_cloudwatch_log_group` | log group name |

A family is only mapped when its import ID is exact and non-secret. Findings
whose identity is ambiguous (for example SNS subscriptions, DynamoDB indexes,
and CloudWatch log streams) are refused with `missing_provider_import_id`
rather than guessed. Families that need a data-plane read, secret value, broad
policy synthesis, or an unsafe provider identity — including SQS queue URLs,
IAM, and KMS — stay refused: IAM and KMS are routed to `security_review_required`
by the safety gate, and unmapped families are refused with
`unsupported_resource_type`.

### Configuration-shape hints

Each ready candidate also carries an optional `config_shape_hint`: a read-only
structural skeleton that tells an operator which arguments to author for the
imported resource. It is guidance, not generated configuration.

| Field | Meaning |
| --- | --- |
| `format` | Always `terraform_resource_skeleton`. |
| `resource_address` | Mirrors `suggested_resource_address`. |
| `provider_alias` | Mirrors the candidate `provider_hint.alias` when present. |
| `required_arguments` | Argument NAMES Terraform requires for the resource type. |
| `notable_optional_arguments` | Commonly authored optional argument NAMES. |
| `omitted_sensitive_arguments` | Sensitive, policy, or data-plane argument NAMES the operator must author out of band. |
| `hcl_skeleton` | A commented `resource` block listing argument names with `<FILL_IN>` placeholders. |
| `manual_fill_warnings` | Operator-language notes that every value is a placeholder. |

The hint is read-only response data. Eshu never writes a `.tf` file, never runs
Terraform, and never imports or mutates cloud state. The hint contains argument
NAMES, the resource-type label, the already-exposed import identity, and the
literal `<FILL_IN>` placeholder only. It never emits a real value: no secret,
no secret metadata, no tag value, no ARN beyond the existing import identity, no
state locator, no private URL, no policy JSON, no environment variable, and no
credential name. Sensitive arguments are listed by name under
`omitted_sensitive_arguments` so the operator authors them manually rather than
having Eshu synthesize a value.

Refused candidates never carry a `config_shape_hint`. The safety gate runs
first, so any finding that fails the gate is returned with a refusal reason and
no hint.

Management status values are:

- `managed_by_terraform`
- `terraform_state_only`
- `terraform_config_only`
- `cloud_only`
- `managed_by_other_iac`
- `ambiguous_management`
- `unknown_management`
- `stale_iac_candidate`

Raw tag values that look credential-like are redacted as `[REDACTED]`.

## Provider-Neutral Cloud Runtime Drift

`POST /api/v0/cloud/runtime-drift/findings` reads active runtime drift
findings for a bounded canonical cloud scope across AWS, GCP, and Azure. It
requires one scope selector: `scope_id`, `account_id`, `project_id`, or
`subscription_id`.

The route aggregates two fact kinds in one query (#5759 follow-up):
`reducer_multi_cloud_runtime_drift_finding` (GCP and Azure findings) and
`reducer_aws_cloud_runtime_drift_finding` (AWS findings; the same fact kind
`POST /api/v0/aws/runtime-drift/findings` reads). `DomainAWSCloudRuntimeDrift`
stays the sole writer for AWS findings, and `DomainMultiCloudRuntimeDrift`
never publishes one for an AWS resource -- this route's aggregation is a
read-side merge, not a change to which reducer domain writes what. An
unfiltered request or `provider=aws` genuinely returns AWS findings;
`provider=gcp` or `provider=azure` reads only the provider-neutral fact kind,
unchanged from before this aggregation existed.

Optional `provider`, `cloud_resource_uid`, and `finding_kinds` filters narrow
the page. `finding_kinds` accepts the provider-neutral drift taxonomy values
such as `orphaned_cloud_resource`, `unmanaged_cloud_resource`,
`unknown_cloud_resource`, and `ambiguous_cloud_resource`. `cloud_resource_uid`
filtering matches only GCP/Azure findings: an AWS finding's canonical identity
is resolved and returned for display, but it is not a stored, filterable
column on `reducer_aws_cloud_runtime_drift_finding`. `limit` defaults to 100
and is capped at 500; use `offset` with `next_offset` when `truncated` is
true. Ordering (`observed_at` descending, then `fact_id`) and pagination are
computed by one query across both fact kinds, so a page stays correct and
duplicate-free across the merged, multi-provider result set.

Each `drift_findings[]` item carries a provider-neutral identity, finding kind,
management status, source state, missing evidence, recommended action, and
safety gate. Raw provider locators (including the AWS ARN) and raw evidence
atoms are not returned. An AWS-origin finding's management status, missing
evidence, and warning flags (folded into `safety_gate`) are derived through
`awsCloudRuntimeDriftDerivedStatus`, the SAME classification
`POST /api/v0/aws/runtime-drift/findings` uses -- not a verbatim copy of the
reducer's stored fields -- so the identical underlying row can never produce
two different safety verdicts depending on which route reads it (#5759
follow-up: a naive copy previously under-reported `security_review_required`
for security-sensitive AWS resource types such as `iam`/`kms`/`rds`). Unsafe
or ambiguous findings are reported with rejected source state and refused
actions rather than silently omitted. Lightweight local profiles return `501
unsupported_capability`.

`GET /api/v0/investigations/drift/packet` (`export_cloud_runtime_drift_packet`
over MCP) reads the same aggregated store, so it also returns AWS findings for
`provider=aws` or an unfiltered request, with the same safety verdict.

## Terraform Config-vs-State Drift

`POST /api/v0/terraform/config-state-drift/findings` reads active
`reducer_terraform_config_state_drift_finding` rows for one bounded Terraform
state-snapshot scope (issue #5442). It requires an exact `scope_id` in the
`state_snapshot:<backend_kind>:<locator_hash>` shape; there is no
account-wide fallback for this domain, unlike the AWS route's `account_id`
filter. Optional `address`, `outcome` (`exact`, `derived`, `ambiguous`, or
`unresolved`), and `drift_kinds` filters narrow the page. `limit` defaults to 100 and is
capped at 500; use `offset` with `next_offset` when `truncated` is true.

This route is provider-neutral and separate from the AWS and multi-cloud
runtime-drift routes above: config-vs-state drift is not cloud-specific.

Each `drift_findings[]` item carries an `outcome`:

- `exact` — a classified per-address finding. `address` and `drift_kind` are
  populated; `drift_kind` is one of `added_in_state`, `added_in_config`,
  `attribute_drift`, `removed_from_state`, or `removed_from_config`.
- `derived` — a classified per-address finding whose `address` depended on an
  unresolved module-prefix fallback (issue #5572), so the address itself is a
  heuristic rather than a resolved fact. `address` and `drift_kind` are
  populated exactly as for `exact`; the difference is confidence, not shape.
  The finding's `evidence[]` carries a `terraform_module_resolution_confidence`
  atom whose `value` names the cause — `external_registry` (a genuinely local
  module source shaped like Terraform Registry shorthand, so its prefix never
  resolved) or `depth_exceeded` (a local module chain deeper than the
  resolver's bound). Expect these findings to appear as spurious
  `added_in_config` / `added_in_state` pairs for the same resource, because
  the config-side address the loader computed does not match the address
  Terraform state records — root-shaped for `external_registry`, or a
  wrongly-shallow module prefix inherited from an ancestor for
  `depth_exceeded`. **Both members of the pair carry `derived`, not just the
  config-side half**: when the loader can unambiguously tell the two findings
  are the same real resource (exactly one low-confidence config-only finding
  and exactly one state-only finding share the same resource type and name),
  it mirrors the confidence cause onto the state-side finding too, so a
  caller filtering `outcome=exact` never gets back one half of a
  known-spurious pair. A `removed_from_config` finding can also carry
  `derived` for the analogous reason: the prior config declaration that
  activated it may itself have depended on the same unresolved-module
  fallback in an earlier generation. The pairing intentionally does not fire
  when a resource type/name combination recurs across more than one
  candidate on either side in the same join (a common shape with generic
  per-module resource names such as `aws_s3_bucket.this`) — an ambiguous
  collision is left at its unpaired outcome rather than risk mirroring the
  cause onto an unrelated resource.
- `ambiguous` — backend-owner resolution found more than one candidate config
  repo for the state snapshot, so no per-address classification ran.
  `address` and `drift_kind` are empty; `ambiguous_owner_candidates` carries
  every competing repo's identity (`repo_id`, `scope_id`, `commit_id`,
  `commit_observed_at`) without picking a winner, for an unscoped (admin,
  local, or shared-key) caller. A scoped token or signed-in scoped browser
  session only ever sees the competing repos it is itself granted: any
  candidate whose `repo_id` is outside the caller's grant is removed from
  `ambiguous_owner_candidates` rather than leaked, and
  `ambiguous_owner_candidates_withheld_count` reports how many were removed.
  The finding's `outcome` always stays `"ambiguous"` in that case -- filtering
  never downgrades a genuinely ambiguous finding into something that looks
  clean just because the caller cannot see every competing repo.
- `unresolved` — backend-owner resolution found **zero** candidate config
  repos for the state snapshot: no Eshu-tracked repo declares this backend
  at all, so no per-address classification ran (issue #5594). `address` and
  `drift_kind` are empty, and `ambiguous_owner_candidates` is empty too --
  unlike the ambiguous case there is no competing evidence to record, only
  the absence of any owner. One `unresolved` row is written per
  state-snapshot scope, so a scope whose backend never resolves is
  distinguishable from a scope that resolved cleanly and simply has no
  drift: both would otherwise return an identical empty page.

The `stale` outcome is not emitted by this version; see
`go/internal/correlation/drift/tfconfigstate/doc.go` for why it is
unreachable with the evidence this handler has today. This route never runs Terraform, imports resources, or mutates
Terraform state. Graph projection remains deferred, mirroring the AWS and
multi-cloud runtime drift routes.

Scoped tokens and signed-in scoped browser sessions see only findings whose
`scope_id` is in the caller's exact `allowed_scope_ids`; a scoped caller
without a matching grant receives an honest empty page rather than a 403 or
another tenant's findings. The same grant also bounds
`ambiguous_owner_candidates` per finding (see above), and is enforced twice:
once by the handler's own precheck and again at the SQL layer via the query
filter's `Scoped`/`AllowedScopeIDs` fields, so a defect in either guard alone
cannot leak another tenant's findings.

## Replatforming Selectors

`GET /api/v0/replatforming/selectors` returns the bounded active AWS collector
scopes that can honestly anchor the Replatforming console's existing plan,
rollup, and ownership reads. Each selector carries its canonical `scope_id`,
AWS account, region, service, a human-readable masked-account label, and its
active-generation `finding_count`.

The route intentionally includes active scopes whose finding count is zero.
Those rows mean the collector scope exists and its active generation currently
has no replatforming findings; they are authoritative empty choices, not absent
data. When no active AWS scope exists, `readiness.state` is
`collector_evidence_absent` and the response explains how to restore collector
evidence. `supported_scope_kinds` advertises only `account`, `region`, and
`service`, the dimensions the current bounded reads can enforce without
inventing repository or workload filtering.

`limit` defaults to 100 and is capped at 200. The Postgres read walks the small
active scope inventory in canonical order, counts only each scope's active
generation through the existing `(scope_id, generation_id, fact_kind)` index,
and fetches one lookahead row so `truncated` is explicit. Inactive and
superseded generations are never selector sources.

Scoped tokens and signed-in scoped browser sessions see only exact
`allowed_scope_ids` grants. A scoped caller with repository grants but no AWS
scope grant receives a bounded empty inventory without a selector-store read;
the route does not infer an AWS account or scope from repository identity. That
response uses `readiness.state=no_authorized_scopes`, distinct from missing
collector evidence.

### Replatforming selector observability

The `query.replatforming_selectors` span carries only stable `http.route` and
`eshu.capability` attributes. Canonical scope and account identities stay in the
bounded response body and out of metric labels. Selector discovery failures are
therefore attributable separately from the three plan-section requests.

## Replatforming Rollups

`POST /api/v0/replatforming/rollups` aggregates the same active reducer drift
and IaC findings into bounded rollups by account, environment, and service. It
answers "how much of this account, service, or environment is declared,
applied, observed, unmanaged, stale, ambiguous, or blocked?" without paging
every row-level finding. It requires `scope_id` or `account_id` and the
local-authoritative profile or higher; lower profiles receive
`501 unsupported_capability`. `region`, `finding_kinds`, `limit`, and `offset`
narrow the bounded page; `limit` defaults to 100 and is capped at 500.

The response groups findings under `dimensions.account`, `dimensions.environment`,
and `dimensions.service`. Each bucket carries:

- `source_state_counts`: a count per provider-neutral source-state taxonomy
  value (`exact`, `derived`, `partial`, `ambiguous`, `stale`, `unavailable`,
  `unsupported`, `unknown`, `rejected`). The full vocabulary is always present;
  `unsupported`, `stale`, and `unavailable` are never folded into a clean total.
  See the [source-state taxonomy](../replatforming-source-state-taxonomy.md).
- `readiness`: `import_ready`, `needs_review`, and `refused` counts. These
  mirror the row-level Terraform import-plan outcomes, so the rollup's
  `import_ready` total agrees with that surface for the same findings. A
  safety-gate refusal is counted as `refused`, never `import_ready`.

Attribution is never guessed. A finding with more than one distinct service or
environment candidate is counted under the explicit `__ambiguous__` bucket key;
a finding with no candidate is counted under `__unattributed__`. The
account-wide `source_state_totals` and `readiness_totals`, plus
`recommended_next_checks`, give an operator a single at-a-glance adoption and
readiness view. When `truncated` is true the rollup covers only the bounded
page; re-run with `offset` or a tighter scope for a full rollup.

Scoped tokens and signed-in scoped browser sessions see rollups aggregated
only over findings whose `scope_id` is in the caller's exact
`allowed_scope_ids` AWS collector-scope grant; a repository-only or empty
grant returns a bounded empty rollup without a store read.

## Replatforming Posture

`GET /api/v0/replatforming/posture` aggregates CloudResource nodes by provider,
account, and resource type. A resource is IaC-managed when a Terraform state
resource is `APPLIED_AS` it, a Kubernetes node, PVC, ingress, gateway route, or
external secret is `BACKED_BY`, `EXPOSED_VIA`, or `READS_REMOTE_SECRET` to it,
or it carries `managed_by = crossplane`.

The response adds IaC footprint counts and a per-type portability tier, target
equivalent, and migration effort for `target_cloud` (`gcp` default, `azure`,
`kubernetes`). Ephemeral runtime types (ENIs, ECS tasks, log groups) stay out
of totals unless `include_ephemeral=true`, but always count in
`summary.rogue_ephemeral_count`. Over 5000 groups, `limitations` says so.

`GET /api/v0/replatforming/rogue-resources` pages unmanaged resources (`limit`
1-200, `offset` 0-10000) by account, type, name, and uid, with `total_count`
and `next_offset`. Scoped tokens see only granted scopes.

## Replatforming Plans

`POST /api/v0/replatforming/plans` composes one bounded, truth-labeled
replatforming plan over the same active AWS IaC management and runtime-drift
findings. It does not introduce a new evidence source: it reuses the
unmanaged-resource read and the Terraform import-plan composition and projects
them onto the provider-neutral
[replatforming plan contract](../replatforming-plan-contract.md). The route is
read-only and never runs Terraform, imports resources, or mutates cloud or
repository state.

`scope_kind` is required and names the primary plan dimension: `account`,
`region`, `service`, `workload`, `repository`, `environment`, or `resource`.
The read is still bounded by the AWS scope, so `scope_id` or `account_id` is
required; `region`, `arn`/`resource_id`, `finding_kinds`, `limit`, and `offset`
narrow the page. `limit` defaults to 100 and is capped at 500.

Each migration packet item carries its `management_status`, `finding_kind`,
provider-neutral `source_state` (from the
[source-state taxonomy](../replatforming-source-state-taxonomy.md)),
`safety_gate`, `source_layers`, `owner_candidates`, and an `import_candidate`.
Owner candidates that compete, and every owner candidate on an `ambiguous`
item, name their `ambiguity_reasons`; ownership is never promoted to a single
fabricated owner. An import candidate is `ready` with an import block only for
safety-approved supported `cloud_only` findings, and `refused` with reasons
otherwise. A security-review safety gate forces the item `source_state` to
`rejected`; ambiguous, unknown, and stale management keep their own taxonomy
state.

The plan also orders items into deterministic migration waves and blast-radius
groups. `plan.waves[]` stage items for migration in fixed order —
`wave-1-early-safe` (import-ready, low-blast-radius, non-gated), `wave-2-review`
(non-gated but needing review), then `wave-3-blocked` (safety-gated, rejected, or
ambiguously owned, always last) — and each carries a `rationale` and sorted
`item_ids`. `plan.blast_radius_groups[]` group items by `severity` (`none`,
`low`, `medium`, `high`, `blocked`) in ascending order. Severity comes only from
the dependency-path and missing-evidence counts the findings already carry, never
a guessed dependency; ambiguous, rejected, and safety-gated items are always
`blocked`. Each item is stamped with its `wave_id` and `blast_radius_group`. The
response adds bounded `wave_summaries` and `blast_radius_summaries` (per-wave and
per-group `item_count`) so a consumer can triage staging without walking every
item. See the
[replatforming plan contract](../replatforming-plan-contract.md#waves-and-blast-radius)
for the full ordering rules.

The response is paginated (`limit`, `offset`, `truncated`, `next_offset`) and
carries `recommended_next_calls` for the next page plus the management-status
and drift drill-down reads. The plan's rollup truth never exceeds the
capability's `derived` profile maximum. Lightweight local profiles cannot
materialize the reducer-owned drift and IaC evidence and return
`501 unsupported_capability`.

Scoped tokens and signed-in scoped browser sessions see a plan composed only
over findings whose `scope_id` is in the caller's exact `allowed_scope_ids`
AWS collector-scope grant; a repository-only or empty grant returns a bounded
empty plan without a store read, regardless of the `repository`/`workload`
scope-kind narrowing fields supplied in the request.

## Replatforming Ownership Packets

`POST /api/v0/replatforming/ownership-packets` answers "who likely owns this
unmanaged AWS resource, and what is missing?" For each active reducer drift
finding it composes a bounded ownership packet of owner, repository, module,
service, and environment **candidates** with explicit ambiguity reasons,
confidence, freshness, and the read-only safety gate. It requires `scope_id` or
`account_id` and the local-authoritative profile or higher; lower profiles
receive `501 unsupported_capability`. `region`, `finding_kinds`, `limit`, and
`offset` narrow the bounded page; `limit` defaults to 100 and is capped at 500.

Each packet in `ownership_packets` carries:

- `owner_candidates`: every candidate attribution, grouped by `kind` (`account`,
  `repository`, `module`, `service`, `environment`) with a `confidence` of
  `derived` or `ambiguous`. `exact` is reserved for a reducer-proved match such
  as a matched Terraform state address; a single reducer candidate is `derived`,
  never `exact`. When more than one deterministic candidate of a kind conflicts,
  each candidate is `ambiguous` and carries `ambiguity_reasons` listing the
  contested values. The candidates are never collapsed to a single guessed
  owner.
- `matched_terraform_state_address`, `matched_terraform_config_file`, and
  `matched_terraform_module_path` when the reducer correlated them.
- `source_state`: the provider-neutral source state after the safety gate; a
  refused finding is `rejected` and never reported as ready. See the
  [source-state taxonomy](../replatforming-source-state-taxonomy.md).
- `freshness`: per-item freshness, so a stale or unavailable finding is visibly
  not fresh.
- `missing_evidence`: attribution layers that resolved nothing
  (`service_attribution`, `environment_attribution`, `repository_attribution`,
  `terraform_state_address`), surfaced explicitly rather than read as agreement.
- `recommended_next_calls`: bounded follow-up collector or query calls to
  resolve a missing or contested attribution.

Raw tags remain provenance evidence and never become owner candidates; a
tag or name coincidence never becomes exact ownership. The top-level
`ambiguous_count`, `unattributed_count`, and `rejected_count` give an operator a
single at-a-glance view of how much attribution is contested, missing, or
safety-gated. When `truncated` is true the page is bounded; re-run with `offset`
or a tighter scope.

Scoped tokens and signed-in scoped browser sessions see ownership packets
composed only over findings whose `scope_id` is in the caller's exact
`allowed_scope_ids` AWS collector-scope grant; a repository-only or empty
grant returns a bounded empty page without a store read.

## Content

Portable content lookup uses `repo_id + relative_path`; portable entity lookup
uses `entity_id`. File and entity read responses include `source_backend`.

Deployed HTTP runtimes are PostgreSQL-first for direct content reads. They
return `source_backend=unavailable` instead of reading from a server workspace
checkout when PostgreSQL is disabled or missing a row. Content search requires
the PostgreSQL content store.

Content search `limit` defaults to 50, caps at 200, and uses `offset` (max 10000); entity pages sort by repository ID, path, start line, and entity ID, with `truncated` marking more rows.
Entity search rows clip `source_cache` at 4,096 bytes with row and response markers ([read clip](source-cache-clip.md)). PHP declaration search is documented in [PHP configuration search](php-configuration.md).

## Infrastructure And Impact

`/infra/resources/search` accepts optional `query` plus `category`, `kind`,
`provider`, `environment`, `resource_service`, `resource_category`, and
`limit`. Requests must include either non-empty `query` or at least one
structured filter. `category=cloud` searches canonical `CloudResource` nodes
from cloud collector evidence;
cloud results may include `arn`, `resource_id`, `account_id`, `region`, and
`service_kind`. Provider filters treat `source_system` as a provider fallback
only for `CloudResource` rows; source-system provenance on Terraform-state or
other non-cloud nodes is not returned as a cloud provider. Raw tag and
evidence payload values are not returned by this generic search route.
`limit` defaults to 50 and is capped at 200.

## Cloud Resource Inventory

`GET /api/v0/cloud/resources` is the bounded browse list for cloud-provider
resources projected as `CloudResource` graph nodes. Optional equality filters
are `provider` (`collector_kind`), `resource_type`, `region`, `account_id`,
`service_kind`, `state`, `management_origin` (`declared`, `applied`, or
`observed`), and `owning_repo_id`, plus substring search `q` (minimum 3
characters). Unknown equality values return no rows; invalid `management_origin`
or short `q` returns `400`. `limit` defaults to 50 and caps at 200.

Paging is keyset (`resource_type`, then `id`) with `truncated` (also true when
a bounded `management_origin` scan cap is hit) and `next_cursor`
(`after_resource_type`, `after_id`) using `limit + 1` probing. Each row
projects `id`, `resource_type`, `name`, `provider`, `region`, `account_id`,
`arn`, `service_name` (placeholder-scrubbed), `service_kind`, `state`,
`management_origin`, `owning_repo_id`, `terraform_state_address`, and
allowlisted non-secret per-type `attributes` (omitting empty optional fields).

`GET /api/v0/cloud/resources/summary` returns tenant-grant-enforced grouped
counts (`group_by`: `resource_type` default, `provider`, `service_kind`, `account_id`, `region`, or
`management_origin`; `limit` 1-500, default 100) using the same filters and
owner ledger, returning `group_by`, `total`, `groups`, `count`, `limit`,
`truncated`, and `scope`. With `include_catalog=true` and `group_by` set to
`resource_type`, `service_kind`, or `provider`, supported-type catalog entries
with no observed resources merge in as zero-count buckets over the full group
set before paging (default `false`); `total` still counts only observed
resources. Both routes carry the authoritative-graph truth
envelope (`501` when unsupported by profile, `503` when backend unavailable).

`GET /api/v0/cloud/resource-types` returns the supported cloud resource-type
catalog merged with observed active counts grouped by
`(provider, service_kind, resource_type)`. It accepts `provider`,
`service_kind`, `region`, `account_id`, and `management_origin` filters, and
`include_catalog` (default `true`) controls whether catalog types with no
observed resources appear as zero-count rows. The merge runs over the full
observed set before keyset paging (`limit` 1-500, default 100; `next_cursor`
carries `after_provider`, `after_service_kind`, and `after_resource_type`).
Rows project `provider`, `service_kind`, `resource_type`, `count`, and
`supported`; the response also returns `grouped_by_provider` and
`grouped_by_service_kind` rollups over the full merged set, plus `count`,
`limit`, `total`, `total_types`, `truncated`, `scope`, `include_catalog`, and
`pagination`. The MCP companion tool is `list_cloud_resource_types`.

## Canonical Cloud Inventory Readback

`GET /api/v0/cloud/inventory` is the bounded, paginated, truth-labeled readback
of the reducer-owned canonical multi-cloud resource identity rows
(`reducer_cloud_resource_identity`, one row per `cloud_resource_uid`). Unlike
`GET /api/v0/cloud/resources`, which lists `CloudResource` graph nodes, this
route reads the reducer-resolved canonical identity facts from Postgres, so the
answer is canonical truth rather than a raw provider observation. It is the
read surface for the AWS, GCP, and Azure cloud-inventory admission path.

Optional equality filters: `provider` (`aws`, `gcp`, or `azure`),
`management_origin` (`declared`, `applied`, or `observed`), and the canonical
scope selector `scope_id` (with provider-flavored aliases `account_id`,
`project_id`, and `subscription_id`, all targeting the same canonical scope).
Unknown `provider` or `management_origin` values are rejected with `400`
(`invalid_argument`) so an unrecognized filter never silently returns the full
inventory. `limit` defaults to 50, is capped at 200, and `cursor` is a
non-negative integer offset returned in `next_cursor` of the previous page. The
handler fetches `limit + 1` rows to detect truncation, ordered by
`cloud_resource_uid`.

Each row projects only reducer-resolved canonical fields: `cloud_resource_uid`,
`provider`, `resource_type`, `management_origin`, `scope_id`, `generation_id`,
the provider-neutral `source_state` (derived from `management_origin` per the
[multi-cloud collector contract](../multi-cloud-collector-contract.md) Query
Truth section and the
[source-state taxonomy](../replatforming-source-state-taxonomy.md)), and a
per-layer `evidence` object (`declared`, `applied`, `observed`). When tag
evidence attached to the resource (currently `azure_tag_observation`), the row
also carries `tag_value_fingerprints`: a map of tag key to keyed,
non-reversible value fingerprint, so callers can correlate resources that share
a tag value without the tag value text crossing the wire. When Azure
identity-policy evidence attached to the resource, the row may also carry
`identity_policy_evidence`: capped rows containing only the stable evidence key,
bounded identity/role classes, and keyed principal/client/object/tenant
fingerprints. If the reducer capped those rows for the resource,
`identity_policy_evidence_truncated` is present and true. When Azure Resource
Graph change facts attach to the same admitted canonical resource, the row can
also carry `resource_change_freshness`: bounded freshness evidence with change
type, change time, operation/client labels, actor class/fingerprint, changed
property paths, and a `tombstone_candidate` flag for deletes. Those rows are
investigation hints only; they do not create resources, finalize deletions, or
write graph state. Raw provider identities, locators, raw actors, raw principal
GUIDs, raw assignment scopes, changed values, raw tag values, and credential
names are never echoed. The response
carries the `semantic_facts` truth envelope; when the active query profile
cannot materialize the reducer-owned canonical rows (lightweight local) the
route returns `501` (`unsupported_capability`).

Legacy impact routes accept `limit` with default 50 and cap 200, probe one
extra row, and return `truncated`.

`/impact/blast-radius` accepts `target`, `target_type` (`repository`,
`terraform_module`, `crossplane_xrd`, or `sql_table`), and `limit`. Every
response includes `complete` (bool) and `coverage` (array of
`{edge_type, materialized, reason}`), which report whether the affected set is
known-complete for the query surface: for `sql_table`, `coverage` lists every
graph relationship type the surface conceptually covers (`CONTAINS`,
`QUERIES_TABLE`, `READS_FROM`, `WRITES_TO`, `REFERENCES_TABLE`, `TRIGGERS`,
`INDEXES`, `MIGRATES`, `MAPS_TO_TABLE`) with its current materialization status,
and `complete` is `false` whenever any of them has no graph writer — so a
table reachable only through an unmaterialized edge type is surfaced as a
known gap instead of a silent zero. `MIGRATES` (migration file -> table/view/
function/trigger/index it creates, alters, or DML-writes) is materialized as
of issue #5346. `REFERENCES_TABLE` and `WRITES_TO` are materialized as of
issue #5410; `MAPS_TO_TABLE` remains the disclosed unwritten gap (see
[SQL parser](../../languages/sql.md) and
[Edge Source-Tool Provenance](../edge-source-tool-provenance.md)). SQL-table
blast radius follows view `READS_FROM` edges through at most two hops.

For `crossplane_xrd`, `coverage` lists `CONTAINS` (materialized) and
`SATISFIED_BY` (Claim -> XRD; materialized as of issue #5347 —
`cypher.CrossplaneSatisfiedByEdgeWriter` MERGEs it). `complete` is therefore
`true` for `crossplane_xrd`: both edge types the surface conceptually covers
now have a real writer (see
[Crossplane parser](../../languages/crossplane.md#known-limitations) and
[Edge Source-Tool Provenance](../edge-source-tool-provenance.md)).

Other `target_type` values (`repository`, `terraform_module`) have no
registered coverage gap in this contract and report `complete: true` with an
empty `coverage` array.

`/impact/change-surface/investigate` accepts one graph target family
(`target` + `target_type`, `service_name`, `workload_id`, `resource_id`, or
`module_id`) and/or a code scope (`topic`, `repo_id`, `changed_paths`).
`changed_paths` requires `repo_id`. `max_depth` defaults to 4 and caps at 8;
`limit` defaults to 25 and caps at 100; `offset` caps at 10000. A topic pool cap sets `code_surface.candidate_pool_truncated`; a changed-path symbol cap sets `code_surface.coverage.path_symbols_truncated`; both causes also appear in the response's top-level `coverage` for change-surface, pre-change, and developer-change-plan. Either sets response `truncated`. An empty nonzero-offset topic page reports `coverage.state: partial` and `candidate_pool_status: unknown_empty_page` because no returned row can carry the pool cap marker. Scoped callers with no granted repositories receive no topic-store read. Coverage is derived from authorized rows, so denied rows do not change coverage or truncation fields.

`/impact/pre-change` is the pre-change workflow entrypoint over the same
change-surface evidence. It accepts `changed_paths` or structured `changes`
with `repo_id`, optional `base_ref`/`head_ref` provenance for that
caller-derived diff, and the same optional target/topic fields as change-surface
investigation. Refs alone do not trigger server-side diff derivation; callers
must send `changed_paths`/`changes` or a target/topic. Paths must be
repo-relative; absolute paths and parent traversal fail with `400`. The response
preserves added, modified, deleted, renamed, and copied file statuses, reports
deleted or unmatched paths under `missing_evidence`, carries coverage and
truncation fields, and includes `answer_metadata` plus an AnswerPacket-shaped
`answer_packet`. Unsupported profiles fail closed with `501`, and unavailable
content-backed code-surface evidence returns `503`. A capped changed-path lookup marks unmatched paths `changed_path_lookup_truncated`; any truncated read makes coverage `partial`, including topic-only requests.

`/impact/developer-change-plan` uses the same bounded input families as
`/impact/pre-change` and accepts optional `developer_intent` context from the
caller. It returns `developer_change_plan.v1`, a read-only plan with
changed-file coverage, affected entities, missing evidence, recommended tests,
bounded next calls, action steps, and patch guidance. The route does not
generate or apply patches; stale, missing, or partial graph evidence is reported
as `blocked`, `missing_evidence`, partial AnswerPacket metadata, and follow-up
calls instead of being filled by guesses. Partial coverage or a truncated read sets `blocked` and makes patch guidance unsafe, even with no `missing_evidence` row. Unsupported profiles fail closed with
`501`, and unavailable content-backed code-surface evidence returns `503`.

`/impact/contracts` investigates contract impact from deterministic parser,
spec, or config evidence only. It never creates contract edges from string
similarity or optional semantic output. The first supported family is `http`:
send `family: "http"` plus `provider_repo_id` (or the `repo_id` alias) and
optionally `route`, `method`, `consumer_repo_id`, and `limit`. The handler reads
anchored `Repository -[:EXPOSES_ENDPOINT]-> Endpoint` evidence, returns
provider rows with source kinds/paths, operation ids, workload linkage when
materialized, `coverage`, and `truncated`, and caps `limit` at 100. The `topic`
and `grpc` families are accepted only as explicit family-state readbacks today;
they return `unsupported` family states with reasons until topic/queue and
protobuf/gRPC deterministic projections land. Unsupported runtime profiles fail
closed with `501`, and an unavailable graph backend returns `503`. Scoped tokens
remain denied at the route gate until consumer-side projection can prove
tenant-filtered repository bounds.

`/impact/entity-map` requires `from` and accepts `from_type`, `repo_id`,
`environment`, `relationship`, `depth`, and `limit`. `depth` defaults to 1 and
caps at 4; `limit` defaults to 25 and caps at 100.

The handler normalizes supported prefixes and resolves exactly one typed start
entity before traversal. Ambiguous selectors return candidates without graph
expansion. The default `depth=1` path uses direct incoming and outgoing
relationship-family queries, so high-cardinality repository edges do not expand
before `limit` can bound the result. Deeper requests remain bounded by the same
depth and limit caps, with coverage and truncation fields in the response.
For `depth>1`, the handler runs at most one direct and one deeper traversal per
direction instead of one graph query per relationship family.

Supported first-slice handles include workload/service IDs, workload
instances, repositories, cloud resources, DNS records (`:DNSRecord`, see
[Deployment trace and influence](deployment-trace-and-influence.md#dns-records-and-reverse-provenance)),
Terraform resources/data sources/modules, Kubernetes resources, and file paths.

`/impact/resource-investigation` accepts `query` or `resource_id`, optional
`resource_type` (including `dns` / `dns_record`), `environment`, `max_depth`, and
`limit`. `resource_id` may be the graph id, DNS UID/FQDN, provider resource id,
or cloud ARN. `max_depth` defaults to 4 and caps at 8; `limit` defaults to 25 and caps at 100.

Resolution checks exact resource properties first. A `query` uses bounded
substring matching only when the exact phase returns no candidates;
`resource_id` is exact-only. Distinct exact matches remain ambiguous and are
returned as candidates instead of being selected arbitrarily. Repository access
is applied before each selection limit, so an unauthorized match cannot consume
a visible candidate slot.

When the target resource resolves but no workload usage edge or repository
provenance path is materialized, the response keeps `workloads` and
`provisioning_paths` empty and reports structured `missing_evidence` instead of
inventing an attachment.

`/compare/environments` requires `workload_id`, `left`, and `right`; optional
`limit` defaults to 50 and caps at 200. Config and runtime-setting drift are
reported as limitations when not materialized by the route.

## Relationships Catalog

`POST /api/v0/relationships/catalog` returns the fixed, code-to-cloud typed-edge verb catalog with a bounded whole-graph count per verb. Each verb tile also carries an optional `source_tools` breakdown.

`POST /api/v0/relationships/edges` returns a bounded, source-label-anchored slice of concrete edges for one catalog verb (including `SATISFIED_BY`, `READS_REMOTE_STATE`, and multi-anchor `DEPENDS_ON` across both `Repository` and `Workload` sources). Edges surface an optional `source_tool` field, and the request accepts a `source_tool` filter and opaque keyset `cursor` pagination.

### target_id for IMPORTS is language-qualified

`IMPORTS` targets a `Module`, and a Module's canonical import identity is `(name, language)` — Go's `time` and Python's `time` are unrelated modules that share a name. Those are two nodes in the graph, and they used to project the same `target_id`, `time`, because canonical import Modules carry no `id` or `uid` and the field fell back to the bare name. A caller could not tell the two edges apart.

`target_id` now reads `name@language` for those edges:

| edge target | before | after |
| --- | --- | --- |
| `Module{name: "time", lang: "go"}` | `time` | `time@go` |
| `Module{name: "time", lang: "python"}` | `time` | `time@python` |
| `Module{name: "time"}` (language undetermined) | `time` | `time@` |
| a Module carrying a `uid` | its `uid` | its `uid`, unchanged |

`target_name` is unchanged and still carries the bare module name, so a caller that only displays a label needs no change. A caller that keys, joins, or deduplicates on `target_id` for `IMPORTS` will see the new form. No other verb's `target_id` moves.

Both routes require the local-authoritative profile or higher; lower profiles receive `501 unsupported_capability`. When the graph backend is not wired the routes return `503`.

### Endpoint context (per edge)

Each edge may carry `source_label`, `source_repo_id`, `source_file_path`,
`target_label`, `target_repo_id`, and `target_file_path`, read from the matched
endpoint nodes. Empty values are omitted, and so is a file path that equals the
endpoint name (File nodes).

### source_tool field (per edge)

Each edge in the `edges` array carries an optional `source_tool` string field. It is present when the edge was stamped by the Tier-2 resolver (epic [#3999](https://github.com/eshu-hq/eshu/issues/3999)) and absent or empty for Tier-3 code edges and structural edges whose tool is not tracked at the edge level. Forward-compatibility rule: consumers must treat an absent or empty `source_tool` as "not yet stamped", not as an error.

The canonical vocabulary is defined in [Edge Source-Tool Provenance](../edge-source-tool-provenance.md). A `source_tool` value is always one of the canonical tokens enumerated there; that reference is the authoritative list (this page does not restate a count or subset of it, which would drift).

### source_tools breakdown (per verb tile)

The catalog tile for each verb carries an optional `source_tools` map:

```json
{
  "verb": "DEPENDS_ON",
  "layer": "runtime",
  "count": 1240,
  "evidence": "Runtime dependency",
  "detail": "Workload or repository depends on another workload or repository",
  "source_tools": {
    "ansible": 312,
    "puppet": 88,
    "helm": 840
  }
}
```

The map is only present when the verb has at least one edge whose `source_tool` property is set. Tier-3 code verbs (`CALLS`, `IMPORTS`, …) and Tier-1 self-labeling types that carry no per-edge property have no `source_tools` key.

The breakdown is **whole-graph** (every edge of that type, all source labels), matching the tile `count`, while the `edges` slice is anchored on the catalog entry's configured `source_label` (or union of anchors for `DEPENDS_ON`). So a tile's `source_tools` count for a tool can exceed the number of edges the `edges` endpoint returns when filtered by that same tool when additional source labels also write that verb — the same whole-graph-vs-slice distinction that already applies to `count`.

### source_tool filter (edges request)

`POST /api/v0/relationships/edges` accepts an optional `source_tool` field in the request body:

```json
{"verb": "DEPENDS_ON", "source_tool": "ansible", "limit": 50}
```

When present, only edges whose `r.source_tool` property equals the requested token are returned. The token must be one of the canonical values; an unrecognized value returns `400 Bad Request`. When absent, all edges for the verb are returned regardless of their source tool.

Passing a syntactically valid token does not guarantee matches. Only Tier-2 shared verbs (`DEPLOYS_FROM`, `USES_MODULE`, and similar) stamp `source_tool`, so only those relationships are filterable this way. Tier-1 self-labeling tools — for example `atlantis`, `SATISFIED_BY`, or `READS_REMOTE_STATE` — attribute by edge TYPE and never carry the `source_tool` stamp, so filtering a verb by such a token returns an empty page; query those relationships by verb instead. Consult the per-token tier table in [Edge Source-Tool Provenance](../edge-source-tool-provenance.md) to see which tokens are stamped (and which are Tier-1 only, or dual-tier like `gcp`).

The canonical vocabulary is the closed enum enumerated in [Edge Source-Tool Provenance](../edge-source-tool-provenance.md), which lists every valid `source_tool` token and is kept in lockstep with the `sourcetool.Canonical` set the API validates against. (This page deliberately does not duplicate that list — a second copy drifts out of date.)

### Keyset pagination (`cursor`, `has_more`, `next_cursor`)

`POST /api/v0/relationships/edges` supports opaque keyset pagination aligned with deterministic `(source_label, source_key, target_key)` ordering:

```json
{"verb": "DEPENDS_ON", "limit": 50, "cursor": "<opaque next_cursor token>"}
```

- Responses always include `has_more` (matching `truncated`), emitting opaque base64url JSON `next_cursor` only when `has_more` is `true` and omitting it on terminal or empty pages.
- Empty, whitespace, malformed, unknown-field, or verb/`source_tool`-mismatched `cursor` tokens return `400 Bad Request`.
- Caller repository grants are enforced before `ORDER BY` and `LIMIT` on every page, including continuations.

### Multi-anchor `DEPENDS_ON` and `infra` verbs (`SATISFIED_BY`, `READS_REMOTE_STATE`)

- `DEPENDS_ON` queries both `(:Repository)-[:DEPENDS_ON]->(:Repository)` and `(:Workload)-[:DEPENDS_ON]->(:Workload)` edges via `CALL { ... UNION ALL ... }` with caller grants enforced on both endpoints in every branch.
- `SATISFIED_BY` (`layer: "infra"`) exposes `K8sResource` to `CrossplaneXRD` edges with caller grants bound on both endpoints.
- `READS_REMOTE_STATE` (`layer: "infra"`) exposes `TerraformStateResource` to `TerraformBackend` edges with caller grants bound via `MATCHES_STATE` on the source and `repo_id` on the target.
