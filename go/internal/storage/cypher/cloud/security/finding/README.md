# Cloud Security Finding, Posture & Trusted Advisor Cypher Writer

Upserts and retracts `:CloudSecurityFinding`, `:ResourceVulnerabilityPosture`,
and `:TrustedAdvisorCheck` nodes, verified `:AFFECTS` edges to `:CloudResource`
and `:ContainerImage` nodes, and GuardDuty detector archived count properties
in Neo4j / NornicDB (`graph_writer.go`, `posture_writer.go`,
`trusted_advisor_writer.go`, `detector_archived_writer.go`, `merge.go`) for
`DomainCloudSecurityFindingMaterialization`.

## Contracts

- **Deterministic UID & Cross-Source Coalescing**: `:CloudSecurityFinding`
  nodes are `MERGE`d on `{uid: row.uid}` with `f.id = row.uid`, projecting
  enrichment fields (`fix_available`, `exploit_available`, `epss_score`,
  `cve_id`, `package_name`, `installed_version`, `fixed_version`,
  `remediation_action`, `archived_count`, `platform`, `image_digest`),
  top-level indexed actor/sample properties (`actor_remote_ip`,
  `actor_principal_arn`, `actor_access_key_id`, `actor_role_session_name`,
  `is_sample`), canonical fixed-width UTC nanosecond timestamps
  (`first_seen_at`, `last_seen_at` formatted with
  `CanonicalTimestampLayout`, leaving non-parseable legacy/empty strings
  untouched so lexicographical range-index comparisons match chronological
  order), and full `actor_summary_json` (including `principal_id`,
  `role_session_name`, `user_name`). Each
  contributing `(scope_id, source_service)` pair is recorded in
  `source_contributions_json` and merged in priority order (`guardduty` >
  `inspector2` > `config` > `health` > `securityhub`).
- **No Placeholder Fabrication & Tenant Invariant**: `:AFFECTS` edges strictly
  `MATCH` existing `:CloudResource {uid}` or `:ContainerImage {digest}` nodes
  before `MERGE`, and GuardDuty detector archived metadata strictly `MATCH`es
  existing `:CloudResource {uid}` nodes. Upstream resolution admits an edge
  only when `resource.account_id == finding.account_id` and the resource sits
  in that account's AWS scope partition; member accounts without activation
  materialize edge-less without fabricating placeholders.
- **Per-Source & Contributing-Scope Lifecycle Retraction (eshu-hq/eshu#13074)**:
  `RetractSourceRecords` and `ListScopeSourceServices` discover candidate nodes
  across three deduped probes — `f.scope_id IN $scope_ids`,
  `f.account_id IN $account_ids`, and contributing-scope membership
  `any(s IN coalesce(f.scope_ids, []) WHERE s IN $scope_ids)` — isolating
  `:CloudSecurityFinding` retraction per `(scope_id, source_service)` across
  both `:CloudResource` and `:ContainerImage` `:AFFECTS` edges. A retracting
  scope removes only its own contribution and downgrades surviving coalesced
  nodes (never deleting another scope's contribution); production wiring always
  supplies a non-nil `PostureExistenceReader` (pinned by the reducer bootstrap
  wiring test). In no-reader fallback mode, `RetractFindingsCypher` and
  `RetractScopeFindingsCypher` stay primary-scope-only (`f.scope_id IN
  $scope_ids`) so fallback fails safe stale rather than `DETACH DELETE`ing a
  coalesced node primary-owned by another scope, while
  `RetractAffectsEdgesCypher` keeps the widened node predicate alongside the
  `rel.scope_id IN $scope_ids` edge ownership guard.
  `RetractVulnerabilityPostures` and `RetractTrustedAdvisorChecks` retract
  prior-generation nodes absent from `active_uids` without disturbing
  `:CloudResource` or `:ContainerImage` endpoints. The sibling Postgres
  `FindingStore` (`storage/postgres/cloudposture`) keys on
  `(scope_id, provider, source_service, dedup_key)` with `account_id` as a
  plain column and prunes strictly by `scope_id`, so delegated findings live
  under the emitting admin scope with the member's true `account_id` and admin
  prunes cannot touch member-scope rows.
- **Source Discovery Without a Reader**: `ListScopeSourceServices` returns the
  closed set of finding feeds, including the legacy `inspector` token.

## Telemetry

Emits Cypher execution via the injected `storage/cypher.Executor` and reads via
`PostureExistenceReader` with retryable Neo4j error wrapping.
