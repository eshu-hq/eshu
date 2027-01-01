# AWS IAM projector intents

## IAM CAN_ASSUME projector intents

## Purpose

This package recognizes AWS `aws_iam_permission` trust statements for one
scope generation and builds the reducer intent that asks the reducer to
project those statements into canonical `CAN_ASSUME` edges between committed
IAM `CloudResource` nodes (issue, PR 2 of the trust-graph design).

## Ownership boundary

The package owns only the trust-statement trigger selection, the typed decode
that selection needs, and the reducer-intent value. The root
`internal/projector` package validates scope-generation boundaries, constructs
and owns the immutable fact lookup, preserves family order, and owns
projection lifecycle, queue writes, retries, and telemetry. The reducer's
`DomainIAMCanAssumeMaterialization` handler owns principal resolution, the
canonical-nodes readiness check, the backend-neutral edge write, and readiness
publication.

## Exported surface

- `BuildIAMCanAssumeMaterializationReducerIntent` builds the
  `iam_can_assume_materialization` intent, anchored to the first
  `aws_iam_permission` fact in the generation whose payload decodes and
  carries `policy_source == "trust"`.

See `doc.go` for the full godoc contract.

## Dependencies

The builder depends on `internal/projector/intent.FactLookup`,
`internal/projector/intent.ReducerIntent`, and
`internal/projector/intent.SourceSystem`; this package must not import the
root projector package — root already imports this package to dispatch to it,
so the reverse import would cycle. The trust predicate decodes the
`aws_iam_permission` payload through this package's own
`factschema_decode_iam.go` (`sdk/go/factschema` plus `internal/facts/envelope`
directly), rather than root's classified decode wrapper
(`newProjectorDecodeError` in root's `factschema_quarantine.go`). The single
caller only checks `err != nil`, discarding the decode error's
classification, so the direct `factschema.DecodeAWSIAMPermission` call plus
fact-kind-labeled wrapping is behavior-identical for that check. This mirrors
`ec2`'s `decodeEC2InstancePosture` and `go/internal/reducer`'s own
independent `decodeAWSIAMPermission` copy: the repo keeps decode wrappers per
package rather than shared. The file keeps the `factschema_decode_*.go` name
so `scripts/verify-payload-usage-manifest.sh`, which globs
`factschema_decode*.go` under `go/internal/projector` and AST-scans each
function for a `factschema.FactKindXxx` reference, still discovers it as a
decode seam at its new path.

## Telemetry

This package emits no signal directly. Root intent enqueue remains covered by `eshu_dp_reducer_intents_enqueued_total`; CAN_ASSUME execution is covered by the shared rule-pack instruments `eshu_dp_rule_pack_outputs_total`, `eshu_dp_rule_pack_skipped_total`, and `eshu_dp_rule_pack_stage_duration_seconds`, and the `iam_can_assume_nodes_not_ready` failure class remains the readiness deferral. A permission fact that fails decode is skipped as a candidate with no operator-visible dead-letter.

## Gotchas / invariants

- The `EntityKey` is `aws_resource_materialization:<scope>` — NOT a
  family-distinct key. The edge handler's readiness gate resolves the exact
  `GraphProjectionPhaseCanonicalNodesCommitted` row the AWS resource node
  builders publish for the same scope generation, so trust edges never
  project before the IAM role and user nodes commit. The S3, RDS,
  workload-cloud, AWS relationship, and AWS cloud-image builders share the
  same key for the same reason.
- The builder anchors to the earliest decodable trust statement in original
  input order so the reducer claim is stable across reprojections of the same
  generation. An identity-policy statement ahead of it is skipped; a
  trust-source fact whose payload fails decode (for example a missing
  `principal_arn`) is skipped too, and the scan continues rather than failing
  the build. An identity-only generation enqueues nothing.
- `iamCanAssumePolicySourceTrust` duplicates the collector's
  `IAMPolicySourceTrust` string so the projector does not import the collector
  package for one constant; change both together.
- `SourceSystem` is `SourceRef.SourceSystem` trimmed, falling back to a
  trimmed `CollectorKind`; a blank source ref does not drop the intent.
- The projector never writes a `CAN_ASSUME` edge itself; a trust statement
  whose principals are not yet canonical nodes is deferred by the reducer's
  readiness gate, not fabricated here.

## Verification

Run the package contract tests, ordered fan-out parity and probe-count tests,
the projector package tree, package-doc and path mirrors, dirgate, telemetry
coverage, the payload-usage manifest gate, and the golden-corpus gates
selected by the changed paths.

## Related docs

- [Projector architecture](../../../README.md)
- [Intent contract](../../../intent/README.md)
- IAM CAN_ASSUME trust graph design


## IAM CAN_PERFORM projector intents

## Purpose

This package recognizes AWS `aws_iam_permission` trustable identity
statements and `aws_resource_policy_permission` resource-policy statements for
one scope generation and builds the reducer intent that asks the reducer to
project them into conservative `CAN_PERFORM` effective-permission edges
between committed IAM `CloudResource` nodes (issue, PR4a/PR4b of the
CAN_PERFORM design).

## Ownership boundary

The package owns only the qualifying-fact trigger selection, the typed decode
that selection needs, and the reducer-intent value. The root
`internal/projector` package validates scope-generation boundaries, constructs
and owns the immutable fact lookup, preserves family order, and owns
projection lifecycle, queue writes, retries, and telemetry. The reducer's
`DomainIAMCanPerformMaterialization` handler
(`IAMCanPerformMaterializationHandler`) owns the closed action catalog, the
bounded ARN join, the skip taxonomy, the canonical-nodes readiness check, the
backend-neutral edge write, and readiness publication.

## Exported surface

- `BuildIAMCanPerformMaterializationReducerIntent` builds the
  `iam_can_perform_materialization` intent, anchored to the earliest fact in
  the generation, across both candidate kinds in original input order, that
  either (a) is an `aws_iam_permission` fact whose payload decodes and carries
  `policy_source` `"inline"` or `"attached_managed"`, or (b) is an
  `aws_resource_policy_permission` fact whose payload decodes.

See `doc.go` for the full godoc contract.

## Dependencies

The builder depends on `internal/projector/intent.FactLookup`,
`internal/projector/intent.ReducerIntent`, and
`internal/projector/intent.SourceSystem`; this package must not import the
root projector package — root already imports this package to dispatch to it,
so the reverse import would cycle. The qualifying-fact predicate decodes the
`aws_iam_permission` and `aws_resource_policy_permission` payloads through
this package's own `factschema_decode_iam.go` (`sdk/go/factschema` plus
`internal/facts/envelope` directly), rather than root's classified decode
wrapper or the sibling `cloud/aws/iam/trust` package's independent
`decodeAWSIAMPermission` copy. This package names its own wrappers
`decodeIAMCanPerformAWSIAMPermission` and
`decodeIAMCanPerformAWSResourcePolicyPermission` — distinct from `trust`'s
`decodeAWSIAMPermission` — because
`scripts/verify-payload-usage-manifest.sh` requires every decode seam under
`go/internal/projector` to have a globally unique function name; two packages
independently decoding the same fact kind for different trigger predicates is
expected, but the gate keys seams by bare identifier. The sole caller only
checks `err != nil`, discarding the decode error's classification, so the
direct `factschema.DecodeAWSIAMPermission` /
`factschema.DecodeAWSResourcePolicyPermission` calls plus
fact-kind-labeled wrapping are behavior-identical for that check. This mirrors
`ec2`'s `decodeEC2InstancePosture` and `trust`'s own independent
`decodeAWSIAMPermission` copy: the repo keeps decode wrappers per package
rather than shared. The file keeps the `factschema_decode_*.go` name so
`scripts/verify-payload-usage-manifest.sh`, which globs
`factschema_decode*.go` under `go/internal/projector` and AST-scans each
function for a `factschema.FactKindXxx` reference, still discovers it as a
decode seam.

## Telemetry

This package emits no signal directly. Root intent enqueue remains covered by `eshu_dp_reducer_intents_enqueued_total`; the reducer handler retains the `reducer.iam_can_perform_materialization` span, the `eshu_dp_iam_can_perform_edges_total` / `eshu_dp_iam_can_perform_skipped_total` / `eshu_dp_iam_can_perform_conditioned_total` counters, and its structured completion log. A permission fact that fails decode is skipped as a candidate with no operator-visible dead-letter.

## Gotchas / invariants

- The `EntityKey` is `aws_resource_materialization:<scope>` — NOT a
  family-distinct key. The edge handler's readiness gate resolves the exact
  `GraphProjectionPhaseCanonicalNodesCommitted` row the AWS resource node
  builders publish for the same scope generation, so CAN_PERFORM edges never
  project before the IAM principal and target `CloudResource` nodes commit.
  The trust (`CAN_ASSUME`), S3, RDS, workload-cloud, AWS relationship, and AWS
  cloud-image builders share the same key for the same reason.
- The builder anchors to the earliest qualifying fact across BOTH candidate
  kinds in original input order (`FirstAcrossKinds`), not "earliest of the
  first-checked kind" — an `aws_resource_policy_permission` fact earlier in
  the generation than any qualifying `aws_iam_permission` fact anchors the
  intent. A trust statement (`policy_source == "trust"`) never qualifies here:
  that is the sibling `trust` package's trigger.
  `iamCanPerformIdentityPolicySources` duplicates the reducer's
  `iamCanPerformPolicySourceInline` / `iamCanPerformPolicySourceAttachedManaged`
  constants (`internal/reducer/aws/iam/permissions/catalog.go`) so the
  projector does not import the reducer package for two strings. Change both
  together.
- A candidate fact whose payload fails decode (for example a missing
  `principal_arn` or `resource_arn`) is skipped and the scan continues rather
  than failing the build. A generation with only trust statements, or no IAM
  permission evidence at all, enqueues nothing.
- `SourceSystem` is `SourceRef.SourceSystem` trimmed, falling back to a
  trimmed `CollectorKind`; a blank source ref does not drop the intent.
- The projector never writes a `CAN_PERFORM` edge, resolves a grant, or
  classifies a target resource type here; the reducer's
  `DomainIAMCanPerformMaterialization` handler owns the closed catalog, the
  bounded ARN join, and the `iam_can_perform_edge_writer` call.

## Verification

Run the package contract tests, ordered fan-out parity and probe-count tests,
package-doc verification, the payload-usage manifest gate, the projector
package tree, and the golden-corpus gates selected by the changed paths.

Focused proof: `go test ./internal/projector/cloud/aws/iam/ -count=1`
and `go test ./internal/projector/... -count=1` green, whole-module `go build`
and `go vet` clean.

## Related docs

- [Projector architecture](../../../README.md)
- [Intent contract](../../../intent/README.md)
- [IAM CAN_ASSUME intents](#aws-iam-projector-intents)
- IAM CAN_PERFORM design


## IAM escalation projector intents

## Purpose

This package recognizes AWS `aws_iam_permission` identity statements for one
scope generation and builds the reducer intent that asks the reducer to
project them into conservative `CAN_ESCALATE_TO` privilege-escalation edges
between committed IAM `CloudResource` nodes.

## Ownership boundary

The package owns only the qualifying-fact trigger selection, the typed decode
that selection needs, and the reducer-intent value. The root
`internal/projector` package validates scope-generation boundaries, constructs
and owns the immutable fact lookup, preserves family order, and owns
projection lifecycle, queue writes, retries, and telemetry. The reducer's
`DomainIAMEscalationMaterialization` handler
(`IAMEscalationMaterializationHandler`) owns the closed primitive catalog,
the bounded ARN join, the skip taxonomy, the canonical-nodes readiness check,
the backend-neutral edge write, and readiness publication.

## Exported surface

- `BuildIAMEscalationMaterializationReducerIntent` builds the
  `iam_escalation_materialization` intent, anchored to the earliest fact in
  the generation, across candidate identity statements in original input
  order, that is an `aws_iam_permission` fact whose payload decodes and
  carries `policy_source` `"inline"` or `"attached_managed"`. Either effect
  qualifies: an Allow can arm a catalog primitive and a Deny contributes to
  the grant's deny set.

See `doc.go` for the full godoc contract.


## IAM instance-profile-role projector intents

## Purpose

This package recognizes scanned IAM instance profiles in one scope generation
and builds the reducer intent that asks the reducer to project each profile's
`role_arns` into canonical
`(:CloudResource)-[:HAS_ROLE]->(:CloudResource)` graph edges between the
instance-profile node and its IAM role nodes. The trigger is an
`aws_resource` fact whose decoded `resource_type` is
`aws_iam_instance_profile` — including one with an empty `role_arns` list,
because a no-role generation still has to enqueue so the reducer handler can
retract HAS_ROLE edges a prior generation wrote.

## Ownership boundary

The package owns only the instance-profile trigger selection and the
reducer-intent value. The root `internal/projector` package validates
scope-generation boundaries, constructs and owns the immutable fact lookup,
preserves family order, and owns projection lifecycle, queue writes, retries,
and telemetry. The reducer's `DomainIAMInstanceProfileRoleMaterialization`
domain executes via the bundled declarative rule pack
(`go/internal/correlation/pack/bundled/aws/iam_instance_profile_role.yaml`)
through `rulepack.Handler` (`go/internal/reducer/rulepack/handler.go`) and
`GenericEdgeWriter` (`go/internal/storage/cypher/generic/edge_writer.go`),
which own the profile/role join, retract-first edge lifecycle, and readiness
check against the `CloudResource`-keyspace canonical-nodes-committed phase.

## Exported surface

- `BuildIAMInstanceProfileRoleMaterializationReducerIntent` builds the
  `iam_instance_profile_role_materialization` intent, anchored to the first
  instance-profile `aws_resource` fact observed in the generation.

See `doc.go` for the full godoc contract.

## Dependencies

The builder depends on `internal/projector/intent.FactLookup`,
`internal/projector/intent.ReducerIntent`, and
`internal/projector/intent.SourceSystem`; this package must not import the
root projector package — root already imports this package to dispatch to it,
so the reverse import would cycle. The trigger predicate decodes the
`aws_resource` payload through this package's own `factschema_decode_aws.go`
seam against `sdk/go/factschema`, mirroring `ec2`'s and `s3`'s decode-bearing
builders rather than importing root's classified wrapper.

## Telemetry

This package emits no signal directly. Root intent enqueue remains covered by `eshu_dp_reducer_intents_enqueued_total`; the declarative rule-pack reducer handler emits `eshu_dp_rule_pack_outputs_total`, `eshu_dp_rule_pack_skipped_total`, and `eshu_dp_rule_pack_stage_duration_seconds`.

## Gotchas / invariants

- The `EntityKey` is `aws_resource_materialization:<scope>` — NOT a
  family-distinct key. The handler resolves the canonical-nodes-committed
  phase row `DomainAWSResourceMaterialization` publishes under this exact key
  on the CloudResource keyspace, so HAS_ROLE edges never resolve against
  uncommitted profile or role nodes. Renaming the key silently removes that
  gate.
- The trigger filters on the decoded `resource_type` FIELD, not on
  `aws_resource` fact-kind presence: a generation carrying only non-profile
  AWS resources must not enqueue. Do NOT "tighten" it further to non-empty
  `role_arns`: a no-role profile must still enqueue so the handler's
  retract pass runs (stale-edge retraction).
- A profile fact that fails the typed decode is simply not a trigger — the
  predicate returns false rather than erroring, so a malformed fact never
  enqueues an intent the reducer would dead-letter.
- `SourceSystem` is `SourceRef.SourceSystem` trimmed, falling back to a
  trimmed `CollectorKind`; a blank source ref does not drop the intent.
- The projector never writes the edge itself; the join, retraction, readiness,
  and the HAS_ROLE MERGE all belong to the reducer handler.

## Verification

Run the package contract tests, ordered fan-out parity and probe-count tests,
the projector package tree, package-doc and path mirrors, dirgate, telemetry
coverage, and the golden-corpus gates selected by the changed paths.

## Related docs

- [Projector architecture](../../../README.md)
- [Intent contract](../../../intent/README.md)
- IAM instance-profile role edge design
