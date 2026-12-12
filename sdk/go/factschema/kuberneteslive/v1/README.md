# Kubernetes Live Fact Payloads (schema version 1)

This package holds the schema-version-1 typed payload structs for the
`kubernetes_live` fact family. A reducer handler never reads
`Envelope.Payload["some_key"]` for these kinds directly; it decodes through
the parent `factschema` package's kind-keyed seam (for example
`factschema.DecodeKubernetesLivePodTemplate`) and receives one of these
structs, validated.

- Go import path: `github.com/eshu-hq/eshu-sdk/factschema/kuberneteslive/v1`
- Module: `github.com/eshu-hq/eshu-sdk/factschema` (no `go/internal` imports)

## Purpose

Eighteen Kubernetes live fact kinds decode through this package. The first
four are the original family; thirteen were added by eshu-sdk#108
(Wave 0 of eshu-hq/eshu#12233) as additive minor contracts; and
`kubernetes_live.platform_resource` was added by eshu-hq/eshu#12643 as one
additive minor contract for Argo CD, Crossplane, Karpenter, and Grafana
platform resources.

| Fact kind | Struct | Decode function |
| --- | --- | --- |
| `kubernetes_live.pod_template` | `PodTemplate` | `factschema.DecodeKubernetesLivePodTemplate` |
| `kubernetes_live.relationship` | `Relationship` | `factschema.DecodeKubernetesLiveRelationship` |
| `kubernetes_live.warning` | `Warning` | `factschema.DecodeKubernetesLiveWarning` |
| `kubernetes_live.namespace` | `Namespace` | `factschema.DecodeKubernetesLiveNamespace` |
| `kubernetes_live.service` | `Service` | `factschema.DecodeKubernetesLiveService` |
| `kubernetes_live.ingress` | `Ingress` | `factschema.DecodeKubernetesLiveIngress` |
| `kubernetes_live.node` | `Node` | `factschema.DecodeKubernetesLiveNode` |
| `kubernetes_live.persistent_volume_claim` | `PersistentVolumeClaim` | `factschema.DecodeKubernetesLivePersistentVolumeClaim` |
| `kubernetes_live.persistent_volume` | `PersistentVolume` | `factschema.DecodeKubernetesLivePersistentVolume` |
| `kubernetes_live.config_map_metadata` | `ConfigMapMetadata` | `factschema.DecodeKubernetesLiveConfigMapMetadata` |
| `kubernetes_live.secret_metadata` | `SecretMetadata` | `factschema.DecodeKubernetesLiveSecretMetadata` |
| `kubernetes_live.network_policy` | `NetworkPolicy` | `factschema.DecodeKubernetesLiveNetworkPolicy` |
| `kubernetes_live.hpa` | `HPA` | `factschema.DecodeKubernetesLiveHPA` |
| `kubernetes_live.pdb` | `PDB` | `factschema.DecodeKubernetesLivePDB` |
| `kubernetes_live.external_secret` | `ExternalSecret` | `factschema.DecodeKubernetesLiveExternalSecret` |
| `kubernetes_live.gateway_route` | `GatewayRoute` | `factschema.DecodeKubernetesLiveGatewayRoute` |
| `kubernetes_live.gitops_application` | `GitOpsApplication` | `factschema.DecodeKubernetesLiveGitOpsApplication` |
| `kubernetes_live.platform_resource` | `PlatformResource` | `factschema.DecodeKubernetesLivePlatformResource` |

Each kind has a matching `Encode*` function in the parent package. The
eshu-sdk#108 kinds encode reflectively (`encodeDirectPayload`); `PodTemplate`
keeps its hand-written encoder, which writes every additive key explicitly.

## Ownership boundary

This package owns the Go type definitions and JSON codec for these fact
kinds' payloads. It does not own decode dispatch, schema-version
routing, or required-field validation — that lives in the parent
`factschema` package (`decode.go`, `decode_kuberneteslive.go`). It does not
own graph projection; reducer handlers under `go/internal/reducer` consume
the decoded structs but live outside this module.

## Exported surface

One payload struct per fact kind (see the table above), plus the nested
summaries they share: `PodTemplateContainer`, `ObjectConditionSummary`,
`PodSecurityContextSummary`, `ContainerSecurityContextSummary`,
`ServicePort`, `IngressPath`, `ExternalSecretRemoteRef`, `GatewayParentRef`,
and `GatewayBackendRef`. Two constant sets name closed or producer values:
`SecretObservationSourceInferredRef` / `SecretObservationSourceLiveMetadata`
(the JSON Schema enum for `SecretMetadata.ObservationSource`) and
`ExternalSecretSourceKindExternalSecret` /
`ExternalSecretSourceKindSecretProviderClass` (producer values for the open
`ExternalSecret.SourceKind` string). Every nested-summary field is optional.

## Dependencies

Standalone: no struct in this package imports anything beyond the Go
standard library's implicit `encoding/json` struct-tag contract (there is no
explicit import — every field decodes/encodes through plain JSON tags, no
custom `UnmarshalJSON`/`MarshalJSON`). This package carries no dependency on
`go/internal/...` — see the module `AGENTS.md` for the rule.

## Required vs. optional fields, per struct

Field mutability encodes the contract, per Contract System v1 §3.1
(`https://github.com/eshu-hq/eshu/blob/eb62fa3056/docs/internal/design/contract-system-v1.md`):

- **Required**: a non-pointer field with no `omitempty` tag. The decode seam
  rejects a payload that omits a required field, or supplies an explicit JSON
  null for one, with a classified `input_invalid` error naming the field,
  never a zero-value struct. A present-but-empty value (for example the empty
  string) is a valid observed value and decodes normally.
- **Optional**: a pointer field, or a slice/map carrying `omitempty`. An
  absent optional field decodes to nil, not a defaulted zero value.

| Struct | Required identity fields | Why |
| --- | --- | --- |
| `PodTemplate` | `ObjectID` | The collector emitter (`kuberneteslive.NewPodTemplateEnvelope`) builds it from the validated `ObjectIdentity` before the envelope exists, and the reducer's node-row gate (`kubernetesWorkloadNodeRow`) already drops a pod template lacking it rather than fabricating a `KubernetesWorkload` node. |
| `Relationship` | `RelationshipType`, `FromObjectID`, `ToObjectID` | The collector emitter (`kuberneteslive.NewRelationshipEnvelope`) rejects a blank type or an invalid endpoint identity before the envelope is built, and the reducer's edge classifier (`kubernetesCorrelationIndex.ingestRelationship`) already drops an edge missing any of the three. |
| `Warning` | `Reason`, `ClusterID` | The collector emitter (`kuberneteslive.NewWarningEnvelope`) rejects a blank reason or cluster id before the envelope is built, and the reducer's ingest gate (`kubernetesCorrelationIndex.ingestWarning`) already drops a warning missing `Reason`. |
| `Namespace` | `ObjectID` | The collector emitter (`kuberneteslive.NewNamespaceEnvelope`) builds `ObjectID` from the validated `ObjectIdentity` before the envelope exists, mirroring `PodTemplate`. |
| `Service`, `Ingress`, `Node`, `PersistentVolumeClaim`, `PersistentVolume`, `ConfigMapMetadata`, `NetworkPolicy`, `HPA`, `PDB`, `ExternalSecret`, `GatewayRoute`, `GitOpsApplication` | `ObjectID` | Each is one live object keyed by the collector-derived `ObjectIdentity`, mirroring `PodTemplate`. |
| `SecretMetadata` | `ObjectID`, `ObservationSource` | `ObservationSource` (`inferred_ref` or `live_metadata`, a closed JSON Schema enum) tells a reader whether the metadata fields were read at all, so an absent `SecretType` on an inferred row is not mistaken for an observed empty value. |
| `PlatformResource` | `ObjectID`, `GroupVersionResource`, `Family`, `Kind` | `Family` (`argocd`, `crossplane`, `karpenter`, or `grafana`, a closed JSON Schema enum) and `GroupVersionResource` govern static-kind mapping and the dynamic Crossplane exception; `Kind` supplies the validated Kubernetes Kind. |

Missing a required identity field dead-letters as `input_invalid` rather than
forming an empty-string graph identity or a partial edge — this is the
accuracy fix this package exists to add.

Every other field is optional even though the collector emitter
unconditionally writes most of them (for example `PodTemplate.ClusterID`,
`Namespace`, `ServiceAccount`): the emitter can validly write an empty string
for a cluster-scoped or unlabeled object, and the reducer's existing read
path already tolerates an absent or empty value for every one of them.
Requiring a field the emitter can validly leave empty would dead-letter a
valid fact — the reverse of the accuracy goal, and the reason these fields
stay optional rather than mirroring "always emitted" as "always required."

## No Attributes pass-through

Unlike `awsv1.Resource`/`gcpv1.Resource`, no struct in this package is a
polymorphic generic envelope: each fact kind describes one fixed observation
shape, so the reducer-consumed payload keys are modeled as named fields rather
than an opaque map. The collector also emits boundary and context keys (for
example `collector_instance_id`); the generated schemas are open
(`additionalProperties: true`), so those extra keys are permitted and ignored
on decode. No struct carries an `Attributes map[string]any` catch-all.

## Metadata-only invariant

Nothing in this package can carry a Secret or ConfigMap data value, a
certificate, or an unbounded annotation map:

- `ConfigMapMetadata` and `SecretMetadata` carry data key NAMES
  (`data_keys`, `binary_data_keys`) and have no field that could hold a value.
- `PodTemplate.SecretRefs`, `Ingress.TLSSecretNames`,
  `GatewayRoute.TLSSecretNames`, and `ExternalSecret.TargetSecretName` are
  Secret object NAMES. `ExternalSecretRemoteRef.SecretKey` is a key NAME.
- `Service.Annotations` and `Ingress.Annotations`, like
  `PodTemplate.Annotations`, are allowlisted to a fixed small key set at the
  collector boundary.
- `ObjectConditionSummary` drops the condition message, which can echo
  application data.

`TestKubernetesLiveSchemasCarryNoDataValues` (`schema_gen_kuberneteslive_test.go`)
fails the build if the `pod_template` schema or any eshu-sdk#108 schema
declares a `data`, `string_data`, `binary_data`, `values`, or `*value*`
property.

## Changing a struct

Any field change here is a payload-schema change.

- **Additive optional field** (new pointer/`omitempty` field): a minor schema
  bump. Add the field, regenerate, and commit the schema in the same change.
- **Remove, rename, or narrow a field**: a major schema bump. It needs a
  conversion shim in the parent package's decode seam (`decode.go`,
  `decodeLatestMajor`) — see the module `README.md` — never a silent edit
  here.

Regenerate after any struct change:

```bash
cd factschema
go generate ./...
```

`schema_gen_test.go`'s `TestSchemasHaveNoDrift` fails the build on drift. The
decode seam derives its required-field set reflectively from each struct's
tags (`../../fields.go`), so there is no separate map to update;
`TestDerivedKeySetsMatchGeneratedSchemas` fails if that reflective set ever
diverges from the generated schema, and `TestPayloadStructShapeConvention`
rejects a field shape that would make "required" ambiguous.

## Telemetry

None. This package has no runtime, network, queue, graph, or telemetry
emission path — see the module `README.md`'s no-observability-change note.

## Gotchas / invariants

- The reducer decodes only the latest struct per fact kind. Older-schema-major
  shims live in the parent package's `decodeLatestMajor`, never here.
- `PodTemplateContainer.Ports` carries declared container ports only; no
  runtime port-binding evidence.
- Kubernetes IntOrString values (`ServicePort.TargetPort`,
  `IngressPath.BackendPort`, `PDB.MinAvailable`, `PDB.MaxUnavailable`) are
  strings ("8080", "http", "50%"). Resource and storage quantities
  (`CPURequest`, `RequestedStorage`, ...) are Kubernetes quantity strings, not
  parsed numbers. `RunAsUser` and `FSGroup` are int64, matching the API.
- The valid fixture payloads for `ingress`, `gateway_route`,
  `external_secret`, and `secret_metadata` omit `tls_secret_names`,
  `target_secret_name`, `remote_refs[].secret_key`, and `secret_type`. The
  `collector` module's redaction scanner rejects any key containing `secret`
  today, so a fixture carrying them would fail core's
  `TestFixturePackPayloadsAgreeWithConformance`. See `AGENTS.md`. `EnvKeys` are environment variable NAMES
  only — values are never collected, matching the collector's redaction
  contract.

## Related docs

- `https://github.com/eshu-hq/eshu/blob/eb62fa3056/docs/internal/design/contract-system-v1.md` — §3.1 module layout, §3.2
  decode seam, §5 versioning, §7 migration plan.
- `https://github.com/eshu-hq/eshu/blob/eb62fa3056/docs/internal/contract-system-contributor-summary.md`
- Parent module `README.md` (`factschema/README.md`) — decode seam,
  classified errors, schema generation.
- `factschema/incident/v1/README.md` — the closed-schema (no
  Attributes pass-through) pattern this package's structs mirror.
