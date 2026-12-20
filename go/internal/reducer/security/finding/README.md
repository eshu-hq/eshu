# Cloud Security Finding, Vulnerability Posture & Trusted Advisor Materialization

`reducer/security/finding` implements `DomainCloudSecurityFindingMaterialization`,
binding `cloud_security_finding`, `cloud_resource_vulnerability_posture`,
`cloud_trusted_advisor_check`, `cloud_trusted_advisor_resource`, security
control-plane `aws_resource`, `aws_warning`, and `aws_service_attempt` facts (`fact_bindings.go`) into
normalized `:CloudSecurityFinding`, `:ResourceVulnerabilityPosture`, and
`:TrustedAdvisorCheck` graph nodes, verified `:AFFECTS` resource and
`:ContainerImage` digest edges, and `cloudposture` Postgres read models.

## Contracts

- **Strict Decode & Quarantine**: Every fact envelope decodes through
  `schemadecode.DecodeCloudSecurityFinding`,
  `DecodeCloudResourceVulnerabilityPosture`, `DecodeCloudTrustedAdvisorCheck`,
  `DecodeCloudTrustedAdvisorResource`, `DecodeAWSResource`, `DecodeAWSWarning`,
  or `DecodeAWSServiceAttempt`. Finding extraction preserves additive optional
  `actor_summary` session identity (`principal_id`, `role_session_name`,
  `user_name`) and `is_sample` onto `secfinding.Contribution` without
  fabricating `false` when unset. Invalid payloads (including undecodable
  `aws_resource` facts, #12524) quarantine with `input_invalid` through
  `factdecode.PartitionDecodeFailures` and `factdecode.RecordQuarantinedFacts`
  without poisoning valid records; an unsupported schema major fails the work
  item. An `aws_warning` or `aws_service_attempt` whose `service_kind` names no
  covered service, or on a dedicated scope another service, is skipped before
  the decode, so neither a malformed payload nor an unsupported schema major on
  it is quarantined or fails the work item.
- **Retraction Coverage**: A scope is dedicated when the 4th part of its ID
  names one service (`secfinding.DedicatedServiceSlice`). A 3-part scope, and a
  4-part scope with any other label such as `core`, is multi-service. On a
  multi-service scope each committed generation is a complete snapshot (the
  collector host carries transient failures forward), so a pass that retracts
  findings retracts every source service the graph lists for the scope, and the
  finding store write is complete. A listed service the generation names nothing
  for is absent and retracts with no active findings.
  The reducer reads no activation config. A custom slice such as
  `aws:<account>:<region>:security` covers what its own scope ID wrote plus what
  the generation names (#12530). The graph source listing, the graph retraction,
  and the store prunes are all limited to that scope ID, so a sibling slice's
  records are never retracted, and a service removed from the slice's
  `allowed_services` retracts as this scope's stale data on its next pass that
  retracts findings.
  The pass retracts when the generation names a finding service (finding or
  posture facts, a control-plane resource, or a live `aws_warning` naming
  guardduty, securityhub, or inspector2; `inspector` counts as inspector2) or
  holds no evidence and no quarantined facts at all. A generation that holds
  only other evidence, such as Trusted Advisor facts or an organizations
  account resource, retracts no findings. A scope dedicated to a finding
  service retracts that service whenever the pass runs unless the generation
  has quarantined facts and no decoded security or control-plane evidence. The
  finding store prune follows the graph retraction (#12543): a multi-service
  scope prunes the whole scope, and a dedicated scope sets
  `FindingGenerationWrite.PruneSourceServices` to the observed services plus
  the slice's own finding service (both `inspector2` and `inspector` on that
  slice, which the graph retracts too even when the writer does not list
  `inspector`), so a service the pass does not retract keeps its Postgres rows
  as it keeps its graph nodes. A first-generation pass skips graph retraction,
  so its finding, posture, and Trusted Advisor writes are not complete and
  prune nothing. A control-plane `aws_resource` whose `account_id` is not the
  AWS scope's account is quarantined as `input_invalid`, covers no service, and
  writes no foreign account metadata. An undecodable `aws_resource` missing
  `resource_type` is quarantined as `input_invalid`, and when valid sibling
  findings are present it cannot be attributed to Inspector2 specifically. When
  a generation has quarantined facts and no decoded security or control-plane
  evidence (#12524) — decoded finding, posture, or Trusted Advisor facts,
  account metadata, a control-plane resource, or a covering warning — even if
  unrelated non-security facts or an inspector2 `posture-truncated` warning sit
  beside them, it does not count as empty, so finding retraction is skipped in
  the graph and Postgres read-model stores on either multi-service or dedicated
  sliced scopes (a genuinely empty generation with zero facts and zero
  quarantined facts still retracts as before; a cut posture read is the
  posture exception below). A warning counts whatever its `warning_kind` or
  `error_class`, because the collector attempted the service in this
  generation, so its records in the generation are its whole answer. Records it
  did commit (a truncation or partial-unavailability warning can sit beside
  them), including rows the collector host carried forward after a transient
  failure, stay active. An inspector2 warning also covers vulnerability
  postures. On a dedicated scope only that service's warning counts. An
  undecodable or tombstoned warning covers nothing, and a finding-service
  warning for another account is quarantined with `input_invalid` and covers
  nothing. A live `trustedadvisor` warning covers Trusted Advisor checks the
  same way (#12523), unless its error class is transient (`throttled` or
  `network_timeout`, including a `ClaimBudgetExhausted` loader skip): a
  covering warning-only Trusted Advisor generation retracts prior checks and
  resources in the graph and both stores, checks present in the generation
  stay active, and no finding retracts on it because it is not finding
  evidence. A transient TA warning covers nothing, so prior checks and
  resources stay, even on a `trustedadvisor` slice, with no carry age bound
  until a later pass answers; a truly empty `trustedadvisor` slice still
  retracts. A transient-only TA warning leaves `emptyGen` unchanged
  (matching `main`), and the projector schedules no intent for it. On
  single-region sole-loader claims (`#12482`), `awscarry` carries prior TA
  facts under the carry age bound so those facts cover TA while carried;
  multi-region and unattributed claims still do not carry TA, so this
  transient-TA exclusion remains in place. A finding-service warning never covers
  checks, and on a dedicated scope only the `trustedadvisor` slice's warning
  counts for them.
- **Service-Attempt Coverage (eshu-hq/eshu#12522)**: Live
  `aws_service_attempt` facts act as additive positive coverage evidence without
  disabling absent-service retraction (#12526/#12531) or changing whole-scope
  vs dedicated-slice Postgres prune parity (#12543). Only `outcome == "succeeded"`
  for a finding service (`guardduty`, `securityhub`, or `inspector2`; legacy
  `inspector` maps to `inspector2`; `config` and `health` are not in the
  positive attempt set) matching the scope's account and slice adds that service
  to observed finding coverage (and covers Inspector2 postures), allowing
  zero-finding, zero-detector GuardDuty generations to retract cleanly.
  `failed`, `degraded`, malformed/quarantined, tombstoned, or foreign-account
  attempts add no coverage of their own and alone neither trigger the projector
  nor cause retraction (prior findings and Inspector2 postures survive).
  Conflicting attempts (`succeeded` + `failed`/`degraded` for the same service)
  still schedule a pass through the `succeeded` envelope (the projector
  evaluates one envelope at a time), while the reducer cancels the conflict
  fail-closed so it adds no coverage and causes no retraction. Existing #12520
  covering warnings (`access_denied`, `not_subscribed`, etc.), control-plane
  resources, and finding/posture facts still apply their normal coverage rules
  when present in the same generation. Non-finding attempts
  (`ec2`, `s3`, `trustedadvisor`) and attempts for another dedicated slice are
  skipped before strict decode.
  **Rollout order**: Deploy **core -> producer grants -> collector**;
  `Manifest.validateFactFamilies` rejects ungranted core-owned fact kinds
  fail-closed until core declares `aws_service_attempt` and producer grants
  admit it.
- **Posture Retraction**: A pass replaces the scope's posture set, in the
  graph and the posture store, when the generation holds posture facts, an
  inspector2 control-plane resource, a live inspector2 warning, or a succeeded
  inspector2 `aws_service_attempt`, or the scope is the `inspector2` slice
  (unless blocked by a failed/degraded inspector2 attempt alone or quarantined
  facts with no decoded evidence). A multi-service pass also replaces it when it
  retracts findings and names nothing for inspector2: inspector2 is absent from
  the complete snapshot, so the replacement is empty. This does not depend on
  the finding sources the graph lists, because a resource can hold a posture
  with no finding. A generation that names inspector2 through findings only is
  not absent and leaves postures alone. Nor is inspector2 absent when the pass
  quarantined its evidence for the scope's account (a posture fact, an
  `aws_inspector2_account` control-plane resource, or an `aws_warning`,
  `aws_service_attempt`, or finding naming inspector2 or `inspector`): malformed
  input never turns into absence. A quarantined fact naming another account does
  not count; one with no readable `account_id` does. A dedicated scope for
  another service, and a multi-service pass that retracts no findings, never
  touch postures.
- **Cut Posture Reads (eshu-hq/eshu#12540)**: An inspector2 `aws_warning`
  (`inspector` counts as inspector2) whose `attributes.effect` is
  `posture-truncated` covers no finding service, because
  the posture read emits no finding, so it changes no finding retraction: the
  rest of the generation decides it, and a generation holding only that warning
  (with no quarantined facts) retracts findings like an empty one, on a
  dedicated or multi-service slice too; if quarantined facts sit beside it with
  no decoded security or control-plane evidence, finding retraction is
  skipped. The pass still replaces the posture set — the rows the cut read
  emitted plus the rows the collector host carried forward — unless no decoded
  Inspector2 posture, control-plane resource, or non-truncation warning sits
  beside quarantined Inspector2 posture or control-plane evidence, in which
  case postures stay untouched. Rows past the carry age
  bound are absent from that set and prune. The same effect on a GuardDuty or
  Security Hub warning is an ordinary loader failure of that service: it
  decides the posture set as the plain failure does (see Posture Retraction).
- **Cross-Source Deduplication & Tenant Isolation**: `ComputeUID` shares finding
  UIDs across AWS feeds (`aws:<account>:<region>` + `dedup_key`) so GuardDuty
  direct and Security Hub ASFF coalesce onto one `:CloudSecurityFinding` node,
  while `ComputePostureUID` keys `:ResourceVulnerabilityPosture` by
  `(scope_id, provider, source_service, account_id, region, resource_type, resource_id)`.
  Trusted Advisor checks coalesce canonically by `dedup_key` and link
  `canonical_finding_uid` when matching a Security Hub finding without
  duplicating rows.
- **Correlation Truth (No Placeholders) & Delegated-Admin Tenant Invariant
  (eshu-hq/eshu#13074)**: On AWS-shaped scopes, `cloud_security_finding` facts
  whose `account_id` differs from the scope's own account are admitted only
  when `provider` is `aws` (case-insensitive) and `account_id` is a canonical
  12-digit decimal AWS account ID (fail-closed input validation, not a
  registration check; anything else quarantines as `input_invalid` on
  `account_id`), while posture, Trusted Advisor, control-plane `aws_resource`,
  `aws_warning`, and `aws_service_attempt` foreign-account quarantines stay
  strict. The reducer reads no activation config and performs no Organizations
  roster check: AWS itself gates member finding reads to registered
  delegated-admin credentials, any collector-emitted marker would be
  self-attestation, and delegated-admin security credentials commonly lack
  `organizations:ListAccounts`. Operator control of scope activation and the
  collector's default-off delegated-admin switch form the admission boundary;
  the accepted residual risk is integrity pollution from an operator-activated
  rogue AWS scope fabricating findings with guessed `dedup_key`s, bounded to
  that scope's Postgres rows and graph contributions.
  `:CloudResource` targets resolve by exact ARN, UID, or unambiguous resource
  ID strictly when `resource.account_id == finding.account_id` and the resource
  sits in that account's AWS scope partition (empty scope, the intent scope, or
  an AWS-shaped scope with account equal to `finding.account_id`; non-AWS
  intent scopes keep strict scope equality). A third account's resource never
  matches, and a retracting scope can remove only its own contributions without
  deleting another scope's contribution or a node that retains one. Member
  accounts without their own activation have no `:CloudResource` nodes; their
  findings materialize edge-less with unresolved anchors counted and never
  fabricate placeholder nodes. `:ContainerImage` targets resolve strictly by
  exact `sha256:` `image_digest` (disambiguated by `repository_name` when
  multiple images share a digest, failing closed on ambiguity and never
  fabricating placeholder nodes).
- **Per-Source Lifecycle Retraction & Detector Preservation**: `ARCHIVED` and
  absent findings retract strictly within their `(scope_id, source_service)`
  pair (including delegated member findings matched via `f.scope_ids`), while
  detector-level `archived_finding_count` and sorted `archived_counts_by_type`
  from `aws_guardduty_detector` facts persist on the detector `:CloudResource`
  node across zero-finding retractions.
- **Postgres Read Models**: When wired on `Handler`, persists posture,
  immutable daily snapshots, findings, Trusted Advisor checks/resources, and
  classified AWS Organizations account metadata (`ClassifyAccountEnvironment`)
  to `cloudposture` stores. `cloud_vulnerability_findings` keys on
  `(scope_id, provider, source_service, dedup_key)` with `account_id` as a
  plain column and prunes strictly by `scope_id`: delegated findings persist
  under the emitting admin `scope_id` with the member's true `account_id`, so
  admin-scope grantees see member findings under their true `account_id`,
  member-scope grantees do not (accepted v1 semantics; a member without
  activation has no scope to grant), and an admin prune cannot reach
  member-scope rows.
- **Exposure Projection (#12549)**: Posture rows are written with
  `exposure_tier = ""`; the posture upsert never rewrites `exposure_tier` or
  `open_internet_ports` on conflict. When `Handler.PostureExposureProjector`
  is wired (the locally declared `PostureExposureProjector` interface, which
  `internetexposure.GraphPostureExposureProjector` satisfies), the handler
  calls it once per distinct `(account_id, region)` of the committed,
  non-superseded posture write, so exposure the graph derived first still
  reaches new posture rows. A projection error fails the work item for retry;
  each projection logs `cloud posture exposure projected` with
  `trigger=vulnerability_posture`, `account_id`, `region`, `candidates`,
  `classified`, and `updated`.
- **Incident Correlation (#12857)**: when `Handler.IncidentCorrelation` is
  wired, the handler re-resolves `TRIGGERED_BY_FINDING` for the GuardDuty
  and Security Hub rows it just wrote, through the bridge projector in
  `reducer/incidentfinding`. A correlation error fails the work item.

## Telemetry

Emits root span `telemetry.SpanReducerCloudSecurityFindingMaterialization`,
`FactDecode` quarantine metrics via `factdecode.RecordQuarantinedFacts`, the
`eshu_dp_cloud_security_finding_slice_skipped_warnings_total` counter (label
`service`, `trustedadvisor` included) for covered-service warnings a
dedicated scope kept out of a pass, the
`eshu_dp_cloud_security_finding_transient_ta_warnings_excluded_total` counter
(labels `service`, `error_class`) plus one `transient trusted advisor warning
excluded from coverage` record per transient TA warning kept out of
coverage, and structured completion logging. The completion record carries
`service_slice` (the scope's 4th part as written) and
`retracted_source_services`. Each store write logs `cloudposture store write
completed` (WARN when stale or superseded); the finding write adds
`prune_source_services`, `all` for a whole-scope prune or the list otherwise,
and `prune_status` says whether the prune ran. Each retracted source service
logs one
`cloud security finding source retracted` record with `source_service`,
`coverage_reason` (`facts`, `control_plane`, `warning`, `service_attempt`,
`slice`, `empty_generation`, `absent`), and `active_findings`; a `warning` record also
names the `warning_kind` and `error_class`. `empty_generation` means the
generation holds no finding, posture, Trusted Advisor, or control-plane facts,
no covering warning, and no quarantined facts; `absent` means it holds some of
those, but none for that service. A source listed under the legacy `inspector` token takes its
reason from `inspector2` evidence. A Trusted Advisor retraction a warning
covered logs `trusted advisor checks retracted` with `coverage_reason`
(`facts` outranks `warning`, as for finding services), `warning_kind`,
`error_class`, and `active_checks`. Each graph posture retraction logs one
`cloud vulnerability postures retracted` record with
`source_service=inspector2`, `coverage_reason` (the values above, plus
`posture_truncated` when a cut posture read is the only inspector2 signal), and
`active_postures`; a `warning` record also names the `warning_kind` and
`error_class`. The record reports a replaced set, not a count of deleted rows.
The span carries
`warning_observed_services` when a warning covered a service (a covering
`trustedadvisor` warning included; a transient one is not named),
`posture_truncated_services` when a warning reported a cut posture read, and
`attempt_observed_services` when a succeeded `aws_service_attempt` covered a
finding service. When an AWS-shaped pass admits delegated findings
(`payload.account_id != scope_account`), it emits one structured
`delegated cloud security findings admitted` log record carrying `scope_id`,
`generation_id`, `delegated_member_accounts` (distinct count), and
`delegated_findings` (count); counts only, with per-account provenance recorded
in finding contributions.
