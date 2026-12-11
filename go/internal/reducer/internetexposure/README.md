# internetexposure

## Purpose

Derives conservative internet-exposure state for EC2 instances, S3 buckets, and
indirect AWS/edge ingress paths, projecting properties and edges onto
`:CloudResource` graph nodes. Three execution paths live in one family:

- `DomainEC2InternetExposureMaterialization` (#1301): projects
  `ec2_instance_posture` facts joined against ENI `aws_relationship` facts
  (`ec2_network_interface_attached_to_resource`,
  `ec2_network_interface_uses_security_group`) and `aws_security_group_rule`
  facts. Gates on the EC2 `cloud_resource_uid` / `canonical_nodes_committed`
  phase (`ec2_instance_node_materialization:<scope>`). A public IP alone never
  means exposed — exposure requires an observed internet-ingress rule on an
  attached security group. Missing ENI/SG/rule evidence stays
  `state=unknown`; raw public IP addresses are never persisted.
- `DomainS3InternetExposureMaterialization` (#1232): projects
  `s3_bucket_posture` facts resolved through the same scoped `aws_resource`
  S3 bucket join index `LOGS_TO` uses. Gates on the `cloud_resource_uid` /
  `canonical_nodes_committed` phase. Posture whose source bucket did not scan
  as an S3 node produces no row (`source_unresolved`); unknown or partial
  posture stays `state=unknown` with a nil boolean.
- Phase 2 indirect public exposure inside `DomainAWSRelationshipMaterialization`
  (#12305): projects `:CloudResource-[:EXPOSED_VIA]->:CloudResource` edges and
  disjoint `indirect_exposure_*` properties on `:CloudResource` nodes via
  `IndirectExposureWriter` (`LockOnlyGate` family `"indirect_exposure"`).
  Resolves ALB/NLB (`alb_target`, `nlb_target`), `aws-global` CloudFront origins
  (`cloudfront_origin`), and API Gateway REST/HTTP routes (`apigw_lambda`,
  `apigw_vpc_link`), filters out unhealthy/draining/unused/unavailable target
  group targets, supplements ASG membership via `aws_autoscaling_group`
  `InstanceIDs`, and joins WAFv2/Cloudflare WAF posture (requiring active
  enabled rules with non-empty `managed_ruleset_refs` or managed phase/kind for
  Cloudflare `protected_l7`, keeping custom/rate-limit/zero-enabled rulesets at
  `waf_no_l7_rules`, and merging posture across all CloudFront aliases and
  attached AWS WAFv2 ACLs) while marking unprotected ALB/origin chains with
  `origin_bypass_risk`. Non-internet `not_exposed`/`unknown` node rows are
  emitted only for local-scope backends so cross-slice internal load balancers
  never clobber sibling exposure.

This package moved out of the flat `internal/reducer` root under issue #6061.

## Ownership boundary

This package owns both standalone additive domain definitions and their
handlers, all three row extractors (`ExtractEC2InternetExposureRows`,
`ExtractS3InternetExposureRows`, `ExtractIndirectExposureRows` /
`ExtractIndirectExposureFromMixed` / `ExtractIndirectExposureWithCrossScope`)
and Phase 2 `CommitIndirectExposure`, tallies and skip vocabularies, the
conservative-exposure contract (unknown-not-false, no raw IP / policy / ACL /
object persistence, retract-before-write for standalone EC2/S3 handlers, generation-scoped
write-then-retract for cross-generation Phase 2 `CommitIndirectExposure`, and
scope-wide retract-before-write for retries, reopens/replays, and
same-generation refresh (`sameGenRefresh`) in Phase 2 `CommitIndirectExposure`,
never create a node), and both `...NodesNotReadyFailureClass` storage literals.

It does **not** own the `aws_resource` / `ec2_instance_posture` /
`s3_bucket_posture` / `aws_relationship` / `aws_security_group_rule`
decoders (`schemadecode`), the CloudResource uid derivation and the S3 bucket
join index (`cloudjoin`), quarantine (`factdecode`), the scoped fact read
(`factload`), or readiness phases (`gpphase`). Registration stays in the
reducer root (`defaults_additive_domains_cloud_posture.go`), the domain
constant aliases stay in the root (`intent_domain_platform.go`), and the
Cypher node writers live under `internal/storage/cypher`.

## Exported surface

- `ExposureTier`, `ExposureTierRank`, `HigherExposureTier`,
  `NormalizeOpenInternetPorts`, `ExposureAssessment`, `EC2ExposureTierInput`,
  `DeriveEC2ExposureTier`, `LambdaTriggerKind`, `LambdaTrigger`,
  `LambdaExposureInput`, `DeriveLambdaExposure` — standardized 6-tier
  `exposure_tier` and sorted `open_internet_ports` derivation for EC2
  instances and Lambda functions (API Gateway REST/HTTP, Function URL,
  CloudFront, ALB; issue #12456). Direct EC2 and Phase 2 indirect writers own
  strictly disjoint `ec2_direct_exposure_tier` /
  `ec2_direct_open_internet_ports` and `indirect_exposure_tier` /
  `indirect_open_internet_ports` component properties and synthesize canonical
  `exposure_tier` (highest rank) and deduplicated `open_internet_ports` in
  dialect-safe Cypher on both upsert and retract (clearing both to `null` when
  both component tiers are `null`). Phase 2 indirect exposure projects only
  `:CloudResource` nodes and never fabricates `aws_ecr_image` `:CloudResource`
  rows; cross-scope ECR `:ContainerImage` (`oci-descriptor://...`) exposure
  derivation (`DeriveECRImageExposure`, `DeriveECRImageExposures`) lives in
  `go/internal/security/exposure` for Wave 3 (`#12458`).
- `EC2InternetExposureMaterializationDomainDefinition`,
  `S3InternetExposureMaterializationDomainDefinition` — the root exposure
  registry (`defaults_additive_domains_cloud_posture.go`)
- `EC2InternetExposureMaterializationHandler`,
  `S3InternetExposureMaterializationHandler` — the root registry above
- `EC2InternetExposureNodeWriter`, `S3InternetExposureNodeWriter`,
  `IndirectExposureWriter` — `cmd/reducer`; `defaults.go` declares
  `DefaultHandlers.EC2InternetExposureNodeWriter`,
  `DefaultHandlers.S3InternetExposureNodeWriter`, and
  `DefaultHandlers.IndirectExposureWriter` with these types directly — no root
  compat file
- `CrossScopeIndirectExposureInput`, `ExtractEC2InternetExposureRows`,
  `ExtractS3InternetExposureRows`, `ExtractIndirectExposureRows`,
  `ExtractIndirectExposureFromMixed`, `ExtractIndirectExposureWithCrossScope`,
  `HasLiveEC2InstancePosture`, `CommitIndirectExposure` — extraction,
  explicitly typed cross-region CloudFront / Cloudflare WAF augmentation (backed
  by Postgres defaults of `2000` `aws-global` targets and `100` active
  Cloudflare scopes / `2000` `cloudflare_waf_ruleset` rows with a 30s per-store
  TTL cache, failing closed to `waf_posture=unknown` when rulesets or global
  targets truncate), EC2 posture gating, and graph-commit helpers for EC2 direct
  exposure, S3 exposure, and Phase 2 indirect public exposure
  (`DomainAWSRelationshipMaterialization`)
- `PostureExposureProjector`, `GraphPostureExposureProjector`,
  `PostureExposureStore`, `GraphQueryRunner`, `WithPostureExposureProjection`
  — projection of canonical `:CloudResource` `exposure_tier` /
  `open_internet_ports` into Postgres `cloud_vulnerability_posture_current`
  (#12549). `cmd/reducer` builds the projector over the graph reader and
  `cloudposture.PostureStore`; `DefaultHandlers.CloudPostureExposureProjector`
  threads it to the EC2 direct handler, the Phase 2 indirect writer (decorated
  by `WithPostureExposureProjection`), and the security finding reducer. The
  graph read runs inside `PostureStore.ReconcileExposure`'s per-(account,
  region) advisory lock, so projections land in read order. A resource
  resolves only on exactly one in-region match by `resource_id` or ARN with an
  in-enum tier; anything else projects as unclassified (`""`), never
  `PRIVATE`, and a retracted graph tier clears the Postgres row.
- `EC2InternetExposureNodesNotReadyFailureClass`,
  `S3InternetExposureNodesNotReadyFailureClass` —
  `internal/storage/postgres`'s readiness claim gate — storage contract
  literals, not just Go identifiers — called directly, no root compat alias

See `doc.go` for the godoc-rendered contract.

## Dependencies

`reducer/contract`, `reducer/cloudjoin`, `reducer/factdecode`,
`reducer/factload`, `reducer/gpphase`, `reducer/payloadcore`,
`reducer/schemadecode`, `internal/facts`, `internal/telemetry`,
`internal/truth`, `internal/storage/postgres/cloudposture` (types for the
#12549 posture exposure projection), `pkg/log`, `sdk/go/factschema`,
`sdk/go/factschema/aws/v1`.
Never `internal/reducer`, never a sibling family package.

## Telemetry

Four standalone package instruments cover EC2/S3 direct exposure:
`eshu_dp_ec2_internet_exposure_decisions_total` (dimensioned by `outcome` /
`reason`), `eshu_dp_ec2_internet_exposure_skipped_total` (dimensioned by
`skip_reason`), `eshu_dp_s3_internet_exposure_decisions_total`, and
`eshu_dp_s3_internet_exposure_skipped_total`. Every name verified against
`internal/telemetry/instruments.go`. Both tallies are map-driven and emit
only observed keys (`missing_identity` / `tombstone` for EC2,
`source_unresolved` for S3), so a quiet generation emits no per-reason
series; neither handler records a zero count — the completion log is the
always-present record. Each EC2/S3 run's completion log carries the fact counts,
`row_count`, `decisions`, `reasons`, `exposure_tiers` (EC2 direct exposure
tier tally), `skipped_by_reason`, and per-stage
`load_facts` / `derive` / `retract` / `graph_write` /
`total_duration_seconds` fields — the same fields the pre-move root files
logged. Phase 2 indirect exposure runs inside
`DomainAWSRelationshipMaterialization` (covered by
`eshu_dp_aws_relationship_edges_total`, `eshu_dp_reducer_executions_total`,
`eshu_dp_reducer_run_duration_seconds`, and `LockOnlyGate` metrics under
`family="indirect_exposure"`) and logs `"indirect exposure phase 2 completed"`
with `edge_count`, `node_count`, `exposure_tiers` (indirect exposure tier
tally), `bypass_risk_count`, `unresolved_target_count`,
`skipped_unhealthy_target_count`, `global_exposure_truncated`,
`cloudflare_waf_truncated`, `same_gen_refresh`, and `skip_retract`, alongside structured WARN logs
on truncated cross-scope reads or missing cross-scope loaders when relevant
resources exist, and span attributes `indirect_exposure.global_targets_truncated`
and `indirect_exposure.cloudflare_waf_truncated`. Malformed facts are
quarantined via `eshu_dp_reducer_input_invalid_facts_total`.

The #12549 posture exposure projection adds no instruments. Each EC2 direct
or Phase 2 commit that runs it logs `cloud posture exposure projected` with
`trigger` (`ec2_direct_exposure` or `indirect_exposure`), `account_id`,
`region`, `candidates`, `classified`, and `updated` (the enclosing handler's
completion log carries the stage durations), and
sets `posture_exposure.candidates`, `posture_exposure.classified`, and
`posture_exposure.updated` on the active span. A projection failure fails the
work item with a wrapped error so the queue retries it.
