# Query Security Package (`go/internal/query/security`)

Serves security posture and cross-domain CVE correlation HTTP handlers mounted
onto `APIRouter` and exposed through `coreserve.NewCoreServeMux`.

## Route Contracts

- **Toxic Combinations**: `GET /api/v0/security/toxic-combinations` (`security.toxic_combinations.list`)
  - `RequiredProfile`: `local-authoritative`, truth ceiling: `derived`, `LocalLightweight`: `501`
- **Cloud Security Findings**: `GET /api/v0/security/findings` (`security.findings.list`)
  - `RequiredProfile`: `local-authoritative`, truth ceiling: `derived`, `LocalLightweight`: `501`
- **Cloud Security Findings Summary**: `GET /api/v0/security/findings/summary` (`security.findings.summary`)
  - `RequiredProfile`: `local-authoritative`, truth ceiling: `derived`, `LocalLightweight`: `501`
- **AWS Scan Coverage Matrix**: `GET /api/v0/security/findings/coverage` (`security.findings.coverage`)
  - `RequiredProfile`: `local-authoritative`, truth ceiling: `derived`, `LocalLightweight`: `501`
  - Reads active-generation `aws_service_attempt` and `aws_warning` facts via `Handler.FindingsCoverage` (`ingestion_scopes` + `fact_records`, compatible with `eshu_api_impact_read` column grants) and classifies each `(account_id, region, source_service)` row into `covered`, `capped`, `not_subscribed`, `unread`, or `failed` with pre-pagination `summary` rollups (`accounts_observed`, `regions_observed`, `counts_by_state`, `counts_by_service`). Optional `account_name` hydration runs against Neo4j when wired.
- **End-to-End CVE Correlation**: `GET /api/v0/security/cve/{cve_id}/correlation` (`security.cve.correlation`)
  - `RequiredProfile`: `local-authoritative`, truth ceiling: `derived`, `LocalLightweight`: `501`
- **Composite DevSecOps Posture**: `GET /api/v0/security/posture` (`security.posture.summary`)
  - `RequiredProfile`: `local-authoritative`, truth ceiling: `derived`, `LocalLightweight`: `501`
- **Top Remediation Actions**: `GET /api/v0/security/remediation/top-actions` (`security.remediation.top_actions`)
  - `RequiredProfile`: `local-authoritative`, truth ceiling: `derived`, `LocalLightweight`: `501`
- **Per-Resource Remediation Rollups**: `GET /api/v0/security/remediation/resources` (`security.remediation.resources`)
  - `RequiredProfile`: `local-authoritative`, truth ceiling: `derived`, `LocalLightweight`: `501`
- **Security Groups Posture**: `GET /api/v0/security/network/security-groups` (`security.network.security_groups`)
  - `RequiredProfile`: `local-authoritative`, truth ceiling: `derived`, `LocalLightweight`: `501`
- **Security Group Rules**: `GET /api/v0/cloud/security-groups/rules` (`security.network.security_groups`, shared telemetry)
  - `RequiredProfile`: `local-authoritative`, truth ceiling: `derived`, `LocalLightweight`: `501`
  - Structured ingress/egress rules with port-range, peer-kind, and public-exposure filters; private CIDRs redacted via `querycontract.RedactCIDR`.
- **Cloudflare Edge & Origin-Bypass Posture**: `GET /api/v0/security/edge/cloudflare` (`security.edge.cloudflare`)
  - `RequiredProfile`: `local-authoritative`, truth ceiling: `derived`, `LocalLightweight`: `501`
  - WAF ruleset entries carry `zone_id`/`zone_name`/`zone_uid`, `phase`, `kind`,
    `rule_count`/`enabled_rule_count`, `action_counts`, `managed_ruleset_refs`,
    and `rule_summaries[]`, decoded fail-closed from the JSON properties the
    reducer stamped on the scope-admitted `CloudResource` node from the active
    `cloudflare_waf_ruleset` fact (`source_fact_id`). Detail is only ever read
    from nodes that pass the caller's `r.scope_id IN $allowed_scope_ids`
    predicate, so rule summaries never leak across scope grants.
- **Bounded CloudTrail Activity Summaries**: `GET /api/v0/security/cloudtrail/activity` (`security.cloudtrail.activity.list`, delegated to `internal/query/security/cloudtrail`)
  - `RequiredProfile`: `local-authoritative`, truth ceiling: `derived`, `LocalLightweight`: `501`
  - Reads active-generation `aws_cloudtrail_activity_summary` facts from PostgreSQL with scoped-token isolation and returns `NOT_OBSERVED` (`reason: permission_denied` when an active `aws_warning` records `warning_kind=permission_denied` & `operation=LookupEvents`, or `uncollected` when absent).
- **Backend Dependency**: Graph (`querycontract.GraphQuery`) for toxic combinations, findings, and findings summary; optional abstract read-only supply-chain, catalog, content, status (`CollectorReadiness`), findings coverage warning (`FindingsCoverage`), and CloudTrail activity (`CloudTrailActivity`) ports (zero raw `sql.DB` or `ReadStore` fields on `Handler`).

## CVE Correlation Container and SBOM Legs

The containers-and-SBOMs legs read image identities and SBOM attachments
with batched store filters (`Digests`/`SourceRepositoryIDs` and
`SubjectDigests`/`RepositoryIDs` on the supply-chain filter types): at most
one bounded read per anchor kind, never one read per digest or per
repository. Correlation sets `SkipMissingEvidence` on its SBOM reads
because it never consumes the missing-evidence probe. If either leg fails,
including a store timeout, the correlation still returns `200` with the
remaining sections and a `containers_and_sboms` missing bridge
(`store_timeout` or `store_error`); cloud-findings and toxic-host leg
failures keep failing the request as before. The batched `LIMIT` is one
global page per anchor kind, so one hot anchor can fill it and per-anchor
recall is no longer guaranteed. The missing-evidence probe now pushes the
repository, workload, and service anchors into the attachment side too, so
a single-anchor caller can newly see `image_to_sbom_evidence_missing` when
attachments for its image digest lack that anchor attribution, which
matches what its list read can see.

## Composite Posture Budget, Legs, and Coverage

`GET /api/v0/security/posture` runs its legs in parallel under one read
budget. `ESHU_QUERY_SECURITY_POSTURE_TIMEOUT` sets it (default `15s`,
accepted `1s` to `25s`, under the `30s` MCP dispatch limit). Wire it with
`ResolvePostureTimeout` into `Handler.PostureTimeout`; a bad value logs a
WARN and uses the default. `context.WithTimeout` keeps an earlier request
deadline, so the tighter limit wins.

Legs: `code_supply_chain`, `cloud_findings`, `toxic_hosts`,
`hardcoded_secrets`, `collector_readiness`, `container_images`,
`sbom_attachments`, `security_alerts`, `k8s_coverage`, `iac_coverage`. Each
leg that runs, or whose backing store is missing, increments
`eshu_dp_query_security_posture_leg_outcomes_total` once with `leg` and
`outcome` (`ok`, `timeout`, `canceled`, `error`, `not_configured`). With no
graph backend, `cloud_findings` and `toxic_hosts` record `not_configured`,
and so do `k8s_coverage` and `iac_coverage` for unscoped, unfiltered callers.
A leg the caller is not eligible for records no outcome and adds a
`NOT_OBSERVED` omission instead: `collector_readiness`, `k8s_coverage`, and
`iac_coverage` for scoped callers, and `k8s_coverage` and `iac_coverage` for
`account_id`/`environment`-filtered callers. `hardcoded_secrets` for a scoped
grant with no repository IDs returns an empty, available sample without a
read and records no outcome. A
failed leg also logs WARN `security posture leg
degraded` (`leg`, `outcome`, `duration_seconds`, `error` truncated to 256
runes) and records an error event on the `query.security_posture` span.
Non-fatal legs degrade into a `truth.omissions` entry whose detail ends in
`timed out after <budget>`, `request canceled`, or `read failed`.
`cloud_findings`, `toxic_hosts`, and an unavailable supply-chain supports
read model still fail the request, after the same log, span, and counter.

Coverage percentages (`correlation_coverage`), each null with an omission
when its leg failed or its denominator is zero:

| Field | Numerator / denominator |
|---|---|
| `oci_labeled_pct` | `container_images_exact_digest` / `container_images_total` (distinct digests) |
| `sbom_coverage_pct` | `sbom_attached_distinct_digests` / `container_images_exact_digest`; null with an omission when the numerator is larger |
| `k8s_workload_linked_pct` | `k8s_workloads_linked` (`RUNS_IMAGE`) / `k8s_workloads_total` |
| `iac_owned_pct` | `cloud_resources_iac_owned` (exact `APPLIED_AS`) / `cloud_resources_total` |
| `dependabot_matched_pct` | `security_alerts_matched` / `security_alerts_total` |

Breakdowns that never widen a headline ratio: `sbom_attached` (attachment
rows), `k8s_workloads_live_bound` (`BINDS_LIVE_WORKLOAD`),
`k8s_workloads_gitops_synced` (`SYNCS_RESOURCE`),
`cloud_resources_tag_correlated` (`TAG_CORRELATED_WITH`, confidence below
0.80), and `cloud_resources_derived_owned` (`DERIVED_OWNED_BY`, derived
confidence). The Kubernetes and IaC counts run only for unscoped, unfiltered
callers.

## Query Parameters (`GET /api/v0/security/findings` & `GET /api/v0/security/findings/summary`)

| Parameter | Type | Validation / Bounds | Default |
|---|---|---|---|
| `group_by` (summary only) | `string` | `account_id\|source_service\|severity\|finding_type\|resource_type\|category` | `account_id` |
| `account_id` | `string` | Optional account filter (`<= 128` chars) | unset |
| `region` | `string` | Optional region filter (`<= 64` chars) | unset |
| `source_service` | `string` | Optional lowercase feed filter (`<= 64` chars) | unset |
| `category` | `string` | Optional lowercase category filter (`<= 64` chars) | unset |
| `finding_type` | `string` | Optional exact finding_type filter (`<= 256` chars) | unset |
| `since` | `string` | Optional RFC 3339 / RFC 3339Nano exact-instant inclusive lower bound on `last_seen_at` (echoed as fixed-width UTC nanoseconds; Cypher widens `f.last_seen_at >= $since_index` by `-15h` for index seeks and pushes exact `datetime(toUpper(f.last_seen_at)) >= datetime($since)` behind a `CASE WHEN` RFC 3339 guard) | unset |
| `until` | `string` | Optional RFC 3339 / RFC 3339Nano exact-instant inclusive upper bound on `last_seen_at` (must be `>= since`; Cypher widens `f.last_seen_at <= $until_index` by `+15h` for index seeks and pushes exact `datetime(toUpper(f.last_seen_at)) <= datetime($until)` behind a `CASE WHEN` RFC 3339 guard) | unset |
| `first_seen_since` | `string` | Optional RFC 3339 / RFC 3339Nano exact-instant inclusive lower bound on `first_seen_at` (echoed as fixed-width UTC nanoseconds; Cypher widens `f.first_seen_at >= $first_seen_since_index` by `-15h` for index seeks and pushes exact `datetime(toUpper(f.first_seen_at)) >= datetime($first_seen_since)` behind a `CASE WHEN` RFC 3339 guard) | unset |
| `first_seen_until` | `string` | Optional RFC 3339 / RFC 3339Nano exact-instant inclusive upper bound on `first_seen_at` (must be `>= first_seen_since`; Cypher widens `f.first_seen_at <= $first_seen_until_index` by `+15h` for index seeks and pushes exact `datetime(toUpper(f.first_seen_at)) <= datetime($first_seen_until)` behind a `CASE WHEN` RFC 3339 guard) | unset |
| `remote_ip` | `string` | Optional exact actor remote IP filter (`<= 128` chars, matches `f.actor_remote_ip`) | unset |
| `principal_arn` | `string` | Optional exact actor principal ARN filter (`<= 512` chars, matches `f.actor_principal_arn`) | unset |
| `access_key_id` | `string` | Optional exact actor public access key ID filter (`<= 128` chars, matches `f.actor_access_key_id`) | unset |
| `role_session_name` | `string` | Optional exact actor role session name filter (`<= 128` chars, matches `f.actor_role_session_name`) | unset |
| `include_samples` | `bool` | Optional `true\|false` opt-in on `/findings` and `/findings/summary` for provider-generated synthetic sample findings (`f.is_sample = true`); when `false`, excludes `f.is_sample = true` while keeping `NULL` and `false` nodes (`/posture`, `/remediation/top-actions`, and `/remediation/resources` always exclude samples with no opt-out parameter) | `false` |
| `q` (list only) | `string` | Optional case-insensitive substring search (`<= 128` chars) across title, finding_type, cve_id, finding_id | unset |
| `sort` (list) | `string` | `severity\|last_seen_desc\|event_count_desc` | `severity` |
| `sort` (summary only) | `string` | `count_desc\|critical_desc\|key_asc` | `count_desc` |
| `view` (list only) | `string` | `compact\|full`; compact clears `affected_resources`, `console_url`, `finding_arn`, `dedup_key` and skips resource hydration | `full` |
| `severity` | `string` | Optional `CRITICAL\|HIGH\|MEDIUM\|LOW\|INFORMATIONAL` | unset |
| `status` | `string` | Optional `ACTIVE\|ARCHIVED\|ALL` | `ACTIVE` |
| `exploit_available` | `bool` | Optional `true\|false` filter on `f.exploit_available = $exploit_available` (unpopulated `NULL` nodes excluded) | unset |
| `fix_available` | `bool` | Optional `true\|false` filter on `f.fix_available = $fix_available` (unpopulated `NULL` nodes excluded) | unset |
| `deduped_only` | `bool` | Optional `true\|false` filter on `size(coalesce(f.source_services, [])) > 1` | unset |
| `dedup_delegated_admin` | `bool` | Collapse identical `dedup_key` rows across delegated-admin and member scopes, preferring copies with non-empty `affected_resources` | `true` |
| `resource` (list only) | `string` | Optional affected resource ARN/ID/UID match (`<= 512` chars) | unset |
| `paged` (list only) | `bool` | Optional `true\|false` filter on inbound `TRIGGERED_BY_FINDING` edges (#12857); `false` lists findings that never paged. Sample exclusion still applies, so paged samples also need `include_samples=true` | unset |
| `limit` | `int` | Integer `1..200` (applies to list rows and summary groups) | `50` |
| `offset` | `int` | Integer `0..100000` on list, `0..10000` on summary | `0` |

## Query Parameters (`GET /api/v0/security/findings/coverage`)

| Parameter | Type | Validation / Bounds | Default |
|---|---|---|---|
| `account_id` | `string` | Optional AWS account ID filter (`<= 128` chars) | unset |
| `region` | `string` | Optional AWS region filter (`<= 64` chars) | unset |
| `source_service` | `string` | Optional closed enum `guardduty\|securityhub\|inspector2\|config` (`400` on invalid) | unset |
| `status` | `string` | Optional closed enum `covered\|unread\|capped\|not_subscribed\|failed` (`400` on invalid) | unset |
| `limit` | `int` | Integer `1..200` | `50` |
| `offset` | `int` | Integer `0..10000` | `0` |

## Query Parameters (`GET /api/v0/security/toxic-combinations`)

| Parameter | Type | Validation / Bounds | Default |
|---|---|---|---|
| `account` | `string` | Optional AWS account filter (`<= 128` chars, matches `f.account_id`) | unset |
| `environment` | `string` | Optional environment filter (`<= 128` chars, matches `f.environment`) | unset |
| `min_factors` | `int` | Optional integer `1..20` (`f.factor_count >= min_factors`) | unset |
| `severity` | `string` | Optional enum `critical\|high\|medium\|low` | unset (all severities) |
| `group_by_host` | `bool` | Merge duplicate toxic combination hits for the same host into one combined row with merged risk rules and weighted score | `false` |
| `limit` | `int` | Integer `1..100` | `25` |
| `offset` | `int` | Integer `>= 0` | `0` |

Invalid query parameters return `400 Bad Request`.

## Indexed Cypher Anchors & Tenant Isolation

All Cypher queries anchor on indexed properties of `:ToxicCombinationFinding`
(zero `AllNodesScan`, zero `NodeByLabelScan`):

1. **Empty scoped grant** (`access.Empty()`): short-circuits with `findings: []`,
   `TruthBasisNoBackendRead`, `ReasonEmptyGrantNoBackendRead`, zero graph calls.
2. **Scoped caller** (`access.Scoped()`): anchors on `f.scope_id IN $allowed_scope_ids`
   (`toxic_combination_finding_scope_id` index), populated from the full grant
   union `ownership.GrantIDs(access)` (`AllowedScopeIDs` ∪ `AllowedRepositoryIDs`)
   so repo-only and AWS-scope tokens filter consistently without empty-list
   fallbacks.
3. **Unscoped caller with `account`**: anchors on `f.account_id = $account`
   (`toxic_combination_finding_account_id` index).
4. **Unscoped caller without `account`**: anchors on `f.severity IN $severities`
   (`toxic_combination_finding_severity` index over `[$severity]` or the closed enum).

Results sort deterministically by `f.risk_score DESC, f.factor_count DESC, f.uid ASC`
and over-fetch `limit + 1` rows to populate `truncated`.

## Convergence & Cross-Domain Semantics

- **Phase 3 materialized findings** (`GET /api/v0/security/toxic-combinations`):
  written by `DomainAWSRelationshipMaterialization` per EC2-owning scope from
  committed sibling-domain Neo4j state (`CAN_PERFORM_BROAD`, `SecurityGroupRule`,
  `SSMHost*`, `AdvisoryGroup`/`RuntimeDeclaration`) with zero cross-domain write
  races and zero new migrations. Sibling domains that arrive later converge on
  subsequent EC2 generations/replays; absent optional signals are always
  surfaced in `omitted_collectors` -> `truth.omissions` rather than treated as
  safe.
- **Real-time triage** (`POST /api/v0/impact/host-blast-radius`): queries live
  committed Neo4j edges directly across all seven triage sections in real time.

- **Normalized cloud security findings** (`GET /api/v0/security/findings`):
  reads coalesced `:CloudSecurityFinding` nodes via strictly indexed entry
  anchors (`account_id`, `severity_label`, `category`, `record_state`,
  `last_seen_at`, `first_seen_at`, `actor_remote_ip`, `actor_principal_arn`,
  `actor_access_key_id`, and `actor_role_session_name`, matching coalesced
  `scope_ids` for scoped grants and `source_services` on feed filters), and
  hydrates linked `:AFFECTS` `:CloudResource` targets in a separate
  single-clause `UNWIND` query.
  - **Sample exclusion & index semantics**: `coalesce(f.is_sample, false) = false`
    is a post-anchor filter (not a standalone strictly-indexed entry anchor).
    The `cloud_security_finding_is_sample` index is provisioned alongside the
    other promoted properties for future sample-only lookups, while current read
    paths rely on the primary entry anchors above. Synthetic sample findings
    (`f.is_sample = true`) are excluded by default (retaining pre-migration
    `NULL` and explicit `false` nodes):
    - `/findings` and `/findings/summary` accept `include_samples=true` to opt
      in to synthetic sample findings (omitting the sample-exclusion predicate).
    - `/posture`, `/remediation/top-actions`, and `/remediation/resources` share
      `buildFindingPredicates` and **always** exclude synthetic sample findings
      with no opt-out parameter.
  - **Rollout replay requirement**: time-filtered reads (`since`, `until`,
    `first_seen_since`, `first_seen_until`) on `/findings` and
    `/findings/summary` widen the indexed Cypher range bounds by `±15h`
    (`$since_index` / `$until_index` / `$first_seen_since_index` /
    `$first_seen_until_index`) and push exact-instant `datetime(...)`
    comparisons (and exact-instant `ORDER BY` / dedup ordering) directly into
    Cypher behind a `CASE WHEN ... =~ <rfc3339>` guard with zero Go prefetch
    or summary row caps, so pre-migration rows that still hold unpadded
    whole-second strings (`2026-12-15T12:00:00Z`) or non-UTC offsets
    (`2026-12-08T10:00:00+02:00`) match, count, aggregate, and sort accurately
    even before replay. Pre-existing `:CloudSecurityFinding` nodes written
    before `#12855` still require the next finding scope generation/replay (or
    an explicit finding-scope replay for stopped sources) to populate promoted
    `actor_*` properties (`actor_remote_ip`, `actor_principal_arn`,
    `actor_access_key_id`, `actor_role_session_name`) and converge stored
    timestamps onto canonical fixed-width UTC nanoseconds
    (`2006-01-02T15:04:05.000000000Z`).

## Truth Omissions & Response Size Budget

When returned findings carry `omitted_collectors` (such as `ssm`, `code_or_iac`,
or `wafv2_or_cloudflare`), `truth.omissions` includes sorted `TruthOmission`
entries describing each missing optional signal. On `GET /api/v0/security/findings`,
absent or truncated findings emit explicit `TruthOmission` entries under
section `findings`, and serialized envelopes stay strictly below `256 KiB`.
On `GET /api/v0/security/findings/summary`, distinct-finding totals are computed
ungrouped before group/byte-budget truncation, and serialized envelopes are
enforced to `<= 16 KiB` (`16384` bytes, inside the 64 KiB MCP budget) with a
`groups` omission carrying the true total group count when truncated.
`exploit_available`/`fix_available` `NOT_OBSERVED` omissions count only
`category='vulnerability'` findings (`vuln_total` minus populated), because
threat and posture findings never carry that metadata. Both endpoints measure
the `?fields=`-projected envelope before budget trimming, so a narrow field
selection fits more rows/groups; `WriteSuccess` then projects the trimmed
response once. Read-time delegated-admin dedup (`delegatedAdminDedupClause`)
unions every duplicate copy's `source_services` into
`deduped_source_services` in Cypher, and the findings list returns that union
as `source_services`, matching the Go resource-filter dedup.

Both `GET /api/v0/security/findings` and `GET /api/v0/security/findings/summary`
also inspect active-generation `aws_warning` coverage facts via
`Handler.FindingsCoverage` (scoped to the caller's grants plus `account_id`,
`region`, and `source_service` filters) so a partial or missing feed never
reads as fresh complete truth:

- **`coverage.unread`**: emitted when active scopes did not read the requested
  finding service (such as `ClaimBudgetExhausted` on `Load` or empty effect,
  `loader-failed`, whole-service `service_skipped`, `*-findings-unavailable`, or
  `*-account-status-unavailable`); also downgrades `truth.freshness.state` from
  `fresh` to `stale` with cause `missing_collector_completion` and bounded
  `next_check` (`list_collectors`), without ever upgrading a worse state
  (`unavailable`, `building`, or existing `stale`).
- **`coverage.capped`**: emitted when active scopes hit a configured finding
  cap (`*-findings-cap-truncated`, or finding-list pagination caps/cycles — for
  `inspector2`, requiring `attributes.stream="emission"` so posture-read
  `ListFindings` caps are excluded), marking counts as a lower bound.
- **`coverage.not_subscribed`**: emitted when active scopes report a source
  service not subscribed (`*-not-subscribed`), distinguishing unsubscribed
  scopes from zero findings even when `total_findings == 0`.
- **`coverage.scopes_truncated`** / **`coverage.warnings_truncated`**: emitted
  (with `total: 0`) when active AWS scope inspection hits the bounded `2000`-scope
  cap or per-scope warning inspection hits the `64`-warning cap.
- **`coverage`**: emitted on non-fatal coverage warning read errors (logged as
  WARN) and downgrades `truth.freshness.state` from `fresh` to `stale` instead
  of fabricating clean coverage. Complete scopes with zero matching coverage
  warnings emit no coverage omission and stay `fresh`.

Coverage omissions are **warning-backed**: accounts with `DISABLED` Inspector v2
status or GuardDuty regions with zero detectors that complete without emitting
an `aws_warning` do not trigger `coverage.not_subscribed` until the collector
emits a warning. Count-aggregation metadata warnings
(`inspector2-finding-aggregations-unavailable` / `ListFindingAggregations`) are
intentionally excluded. When Security Hub cross-region finding aggregation is
enabled, warnings are recorded on the aggregator region scope and will not
appear when filtering solely by a linked region (region filters inspect the
requested region and `aws-global` scopes).
