# sbomattest

Decides which SBOM and attestation documents attach to a container image or
an AMI/EC2 host, and publishes those decisions as durable reducer facts.

This package moved out of the flat `internal/reducer` root under issue #6061. It
is a domain family: it owns one handler and the pipeline behind it, and nothing
else in the reducer depends on its internals.

## What it owns

| piece | file | what it does |
|---|---|---|
| `SBOMAttestationAttachmentHandler` | `sbom_attestation_attachment.go` | the reducer handler the runtime registers |
| `BuildSBOMAttestationAttachmentDecisions` | `sbom_attestation_attachment.go` | turns a batch of fact envelopes into per-document decisions |
| `NormalizedVerificationStatus` | `sbom_attestation_attachment_classify.go` | collapses the raw verification strings producers emit into one vocabulary |
| host subject resolver | `host_subject.go` | resolves AMI (`ami`) and host (`ec2_instance`, `vm_host`, `host`) subjects alongside container digests, detecting conflicting or invalid subjects |
| attachment index | `sbom_attestation_attachment_index.go` | resolves which components a document covers |
| host anchors | `sbom_attestation_attachment_hosts.go` | AMI/EC2 host subjects against SSM host platform observations |
| SLSA index | `sbom_attestation_attachment_slsa_index.go` | the same for SLSA provenance statements |
| evidence bounds | `sbom_attestation_attachment_evidence_bounds.go` | caps and orders the evidence a decision carries |
| `PostgresSBOMAttestationAttachmentWriter` | `sbom_attestation_attachment_writer.go` | persists admitted decisions |
| `SBOMComponentProjector` hook | `read_model_projection.go` | optional `ComponentProjector`: after the attachment write, projects this generation's `sbom.component` facts into `sbom_components_current` with the attached documents' subject digest, repositories, and workloads (#12257). Its error fails the intent; its quarantine is recorded once with the handler's own. |
| `SBOMGraphProjector` hook | `graph_projection.go` | optional `GraphProjector`: after the component read model, projects this generation's `sbom.document` and `attestation.statement` facts into the Neo4j supply-chain graph (#12258), with every decision copied into a `graphmodel.SBOMAttachment`. A cross-scope document this pass re-decided (for example, downgraded to `subject_mismatch` by this generation's `oci.image_referrer`) is projected too, once per owning scope generation, with only that owner's facts and decisions, so the node keeps its own fence and its stale image and component edges retract. A scope that owns no decided document is never projected. Its error fails the intent. |

`SBOMAttachmentStatus` is a status rather than a boolean on purpose. "Attached",
"unverified" and "rejected" are three answers a caller acts on differently, and
collapsing the middle one into either neighbour loses the distinction between a
document that does not apply and one that applies but could not be verified.

## Package boundary

Imports point strictly downward. This package reaches `reducer/contract`,
`reducer/factdecode`, `reducer/factload`, `reducer/factwrite`,
`reducer/payloadcore`, `reducer/schemadecode`, `internal/boundedset`,
`internal/facts`, `internal/telemetry` and `internal/truth`, and it never
imports the parent `internal/reducer` package. The dependency runs the other
way: the root keeps compatibility aliases in the sbom stanza of `compat_correlation.go`
(plus `intent.go` for the fact-kind constant) so its own callers compile
unchanged.

`SBOMAttestationAttachmentFactKind` is the one name shared in both directions.
It is declared in `reducer/contract` and aliased here, because the reducer
root's `supply_chain_impact` family joins against the same fact kind in its
evidence-path construction and its active-fact-kind switches. Putting it in
`contract` is what lets both name it without either importing the other; that is
the same treatment the container-image identity vocabulary got in #6431.

## Telemetry

Handle emits `eshu_dp_sbom_attestation_attachments_total` (labeled by domain
and outcome) once per non-empty attachment status after building a batch of
decisions.

Documents rejected for a malformed payload increment the shared
`eshu_dp_reducer_input_invalid_facts_total` counter instead, which is where an
operator should look first when attachments silently stop appearing. The
reducer executions that run this handler remain covered by
`eshu_dp_reducer_executions_total` and `eshu_dp_reducer_run_duration_seconds`.

## Gotchas

- **Do not import the reducer root from here.** If this package needs a symbol
  the root defines, the symbol is in the wrong place: hoist it to a shared-core
  tier (`payloadcore` for generic helpers, `contract` for vocabulary) and leave
  a root alias, rather than reaching upward.
- **`PayloadStrings` accepts both a scalar and a slice key** for the same
  logical field, because producers disagree about which they emit. Callers that
  read only one will silently miss documents from the other producer.
- **The evidence bounds are a cap, not a filter.** They bound how much evidence
  a decision carries, so a decision with truncated evidence is still a decision;
  do not read a short evidence list as weak evidence.

## Related docs

- [Reducer package](../README.md)
- [Telemetry coverage](../../../../docs/internal/observability/telemetry-coverage.md)
