# AWS Projector Intents

## Purpose

`internal/projector/cloud/aws` groups AWS-specific reducer-intent builders under a
responsibility-first path.

## Ownership boundary

This package owns AWS cloud-runtime drift trigger selection (`BuildReducerIntent`)
and groups AWS child packages (`iam/`, `resource/`) under a responsibility-first
path. Leaf packages select trigger facts and return reducer-intent values. The
parent `internal/projector` package continues to own lookup construction, ordered
fan-out, projection lifecycle, queue writes, retries, and telemetry. Reducer
packages continue to own graph materialization.

## Exported surface

- `BuildReducerIntent` (this package) plus the `iam/` and `resource/`
  family builders. Import the package that owns the required intent family.

See `doc.go` for the package contract.

## Dependencies

Depends on `internal/facts/cloud`, `internal/projector/intent`, and
`internal/reducer`. Must not import `internal/projector` or
`internal/projector/runtime`.

## Telemetry

None. Leaf builders emit no telemetry; projector and reducer runtime signals
retain their existing ownership.

## Gotchas / invariants

- Do not put orchestration, shared mutable state, or provider-wide helpers in
  this namespace.
- AWS leaf builders depend on `internal/projector/intent`, not the parent
  projector package.
- Keep trigger facts, reducer domains, entity keys, reasons, source-system
  derivation, and root fan-out positions stable during path-only moves.

## Child packages

- `iam/` builds the four IAM edge-intent families (CAN_ASSUME, CAN_PERFORM,
  privilege escalation, instance-profile HAS_ROLE).

## Related docs

- [Projector architecture](../../README.md)
- [Naming remediation](../../../../../docs/internal/design/naming-remediation.md)

## AWS cloud-runtime-drift intents (this package)

## Purpose

This package recognizes AWS runtime observation for one scope generation and
builds the reducer intent that asks the reducer to run its bounded AWS ARN
join against active Terraform-state and Terraform-config facts and
re-classify runtime drift for the scope. The trigger is
`aws_resource` fact presence: the projector stays source-local and never
joins AWS resources to Terraform evidence itself, so any AWS resource
observation is reason enough to ask the reducer to re-run its own join.

## Ownership boundary

The package owns only the AWS cloud-runtime-drift trigger selection and
reducer-intent value. The root `internal/projector` package validates
scope-generation boundaries, constructs and owns the immutable fact lookup,
preserves family order, and owns projection lifecycle, queue writes, retries,
and telemetry. The reducer's `DomainAWSCloudRuntimeDrift` handler
(`go/internal/reducer/awscloud/aws_cloud_runtime_drift.go`) owns the bounded ARN join
against `AWSCloudRuntimeDriftEvidenceLoader`, drift classification through the
`aws_cloud_runtime_drift` correlation rule pack, and durable publication of
admitted candidates through `AWSCloudRuntimeDriftFindingWriter`.

## Exported surface

- `BuildReducerIntent` builds the
  `aws_cloud_runtime_drift` intent, anchored to the first `aws_resource` fact
  observed in the generation.

See `doc.go` for the full godoc contract.

## Dependencies

The builder depends on `internal/projector/intent.FactLookup`,
`internal/projector/intent.ReducerIntent`, and
`internal/projector/intent.SourceSystem`; this package must not import the
root projector package — root already imports this package to dispatch to it,
so the reverse import would cycle. The builder triggers on fact presence only
and never decodes the payload, so it carries no `factschema_decode_*` seam.

## Telemetry

This package emits no signal directly. Root intent enqueue remains covered by `eshu_dp_reducer_intents_enqueued_total`; the reducer's evidence load keeps the `reducer.aws_runtime_drift_evidence_load` span (`telemetry.SpanReducerAWSRuntimeDriftEvidenceLoad`).

## Gotchas / invariants

- The trigger is `aws_resource` presence, anchored to the earliest such fact
  in original input order so the reducer claim is stable across
  reprojections. It is not gated on any Terraform-state or Terraform-config
  fact — the reducer, not the projector, decides whether a drift finding
  exists.
- The entity key is `aws_cloud_runtime_drift:<scope>`, distinct from the
  `aws_resource_materialization:<scope>` key the AWS node and cloud-image
  builders share. This domain has no canonical-nodes readiness dependency on
  another AWS builder's phase publication.
- `SourceSystem` is the shared two-tier `projectorintent.SourceSystem`: a
  trimmed `SourceRef.SourceSystem`, falling back to a trimmed
  `CollectorKind`. The pre-extraction root helper
  (`awsCloudRuntimeDriftSourceSystem`) had the identical two-tier body, and
  the child tests pin both tiers. At extraction time that helper had two other
  root callers (`aws_resource_materialization_intents.go`,
  since extracted into `resource/materialization_intents.go`, and
  `observability/coverage/materialization/materialization_intents.go`); both were
  repointed to `projectorintent.SourceSystem` directly rather than left
  calling a now-deleted root function.
- Do not decode the payload, run the ARN join, or classify drift here. The
  reducer handler owns the evidence load, correlation-rule classification,
  and the durable write; this package only decides whether to ask for it.
- Do not move lookup construction, assembly, queue writes, retries, graph
  writes, or telemetry into this package.

## Verification

Run the package contract tests, ordered fan-out parity and probe-count tests,
the projector package tree, package-doc and path mirrors, dirgate, telemetry
coverage, and the golden-corpus gates selected by the changed paths.

## Related docs

- [Projector architecture](../../README.md)
- [Intent contract](../../intent/README.md)
