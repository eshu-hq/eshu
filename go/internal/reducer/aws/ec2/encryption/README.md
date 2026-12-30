# internal/reducer/aws/ec2/encryption

## Purpose

Derives conservative EC2 block-device KMS encryption posture -- `encrypted` /
`not_encrypted` / `mixed` / `unknown`, with a specific reason -- and writes it
as reducer-owned properties on existing EC2 `:CloudResource` nodes. This is
issue. This package moved out of the flat `internal/reducer` root under
issue.

## Ownership boundary

This package owns the block-device KMS posture extraction
(`ExtractEC2BlockDeviceKMSPostureRows`), the additive domain definition and its
handler, and the volume/KMS-key join index used to resolve each instance's
posture.

It does **not** own the `aws_resource`/`aws_relationship`/`ec2_instance_posture`
decoders (`schema`), the CloudResource uid derivation (`join`),
quarantine (`decode`), the scoped fact read (`load`), or readiness
phases (`readiness`). Registration stays in the reducer root
(`defaults_additive_domains_cloud_posture.go`), and the Cypher node writer
lives under `internal/storage/cypher`.

## Exported surface

- `MaterializationDomainDefinition` — the root additive-domain registry
  (`defaults_additive_domains_cloud_posture.go`)
- `EC2BlockDeviceKMSPostureMaterializationHandler` — the root additive-domain
  registry
- `EC2BlockDeviceKMSPostureNodeWriter` — `cmd/reducer`; `defaults.go` declares
  `DefaultHandlers.EC2BlockDeviceKMSPostureNodeWriter` with this type
  directly -- no root compat file
- `ExtractEC2BlockDeviceKMSPostureRows` — no cross-package caller today; kept
  exported for symmetry with the sibling extraction seams
  (`escalation.ExtractIAMEscalationEdges`,
  `group.ExtractSecurityGroupReachability`)
- `EC2BlockDeviceKMSPostureNodesNotReadyFailureClass` —
  `internal/storage/postgres`'s readiness claim gate -- a storage contract
  literal, not just a Go identifier -- called directly, no root compat alias

See `doc.go` for the godoc-rendered contract.

## Dependencies

`reducer/contract`, `reducer/aws/endpoint/join`, `reducer/facts/decode`,
`reducer/facts/load`, `reducer/intents/readiness`, `reducer/facts/payload`,
`reducer/facts/schema`, `internal/facts`, `internal/telemetry`,
`internal/truth`, `pkg/log`, `sdk/go/factschema/aws/v1`. Never
`internal/reducer`.

## Telemetry

| signal | dimensions |
|---|---|
| `eshu_dp_ec2_block_device_kms_posture_decisions_total` | `outcome` (`encrypted`/`not_encrypted`/`mixed`/`unknown`), `reason` |
| `eshu_dp_ec2_block_device_kms_posture_skipped_total` | `skip_reason` (`source_unresolved`/`tombstone`) |

Only outcome/reason pairs and skip reasons observed in a run are emitted: the tally
maps start empty and `recordDecisionCounters` ranges over what the run produced,
so a series first appears when its value is first seen and an absent series
means zero, not a dropped primitive. Span
`reducer.ec2_block_device_kms_posture_materialization`; each handler's
completion log carries per-stage `load` / `derive` / `retract` / `graph_write`
/ `total_duration_seconds`.

## Gotchas / invariants

- The dual readiness gate (EC2 instance-node phase, EBS/KMS CloudResource
  phase) MUST both be committed before a write; a miss on either is retryable
  via `EC2BlockDeviceKMSPostureNodesNotReadyFailureClass`, enrolled in
  `nonCountingReducerRetryFailureClasses` so it never erodes the retry budget.
- The handler never creates a CloudResource node -- it matches by uid only.
  A posture whose EC2 instance node does not exist in this scope generation
  never fabricates one.
- Ambiguous evidence (two conflicting volume facts for the same id, two
  conflicting KMS relationships for the same volume) MUST resolve to
  `state=unknown`, never to a guessed value.
- An unattached, detached, or attachment-mismatched volume is excluded from
  the encrypted count via `ec2BlockDeviceKMSAttachmentReason`, not silently
  treated as encrypted.
- Test helpers (`stubFactLoader`, `ec2BlockDeviceKMSDualKeyLookup`) are
  duplicated from the reducer root by design; do not export a root test
  helper to reach it.

## Related docs

- `go/internal/reducer/README.md`
- `go/internal/reducer/aws/endpoint/join/README.md`
- `go/internal/reducer/intents/readiness/README.md`
- `go/internal/reducer/facts/schema/README.md`
- `docs/internal/observability/telemetry-coverage.md`
