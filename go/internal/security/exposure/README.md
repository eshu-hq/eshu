# exposure

## Purpose

Pure cross-scope security exposure derivation helpers built on the canonical
6-tier `internetexposure.ExposureTier` taxonomy (issues #12456 and #12458).

Real ECR container images live on `:ContainerImage` graph nodes
(`oci-descriptor://...`), not `:CloudResource` nodes, and their active runtime
consumers span AWS ECS tasks, AWS Lambda functions, and Kubernetes
`WorkloadInstance` nodes across scopes. This package provides the
digest-verified exposure inheritance contract for those cross-scope
`:ContainerImage` consumers without coupling ECR image derivation to single-scope
Phase 2 `:CloudResource` indirect-exposure projection.

## Exported surface

- `ECRRuntimeRefKind` (`ECRRuntimeRefECSTask`, `ECRRuntimeRefLambda`,
  `ECRRuntimeRefKubernetes`), `ECRRuntimeReference`, `ECRImageExposureInput` —
  typed runtime workload references and image inputs keyed by immutable
  `sha256:<64-hex>` digest.
- `NormalizeSHA256Digest` — strict `sha256:<64-hex>` canonicalizer that rejects
  tag-only references, wrong-length hex strings, and non-hex characters.
- `DeriveECRImageExposure`, `DeriveECRImageExposures` — derives the highest
  active exposure tier and normalized `open_internet_ports` across ECS, Lambda,
  and Kubernetes references, classifies zero active digest-matched references
  strictly as `UNUSED_IN_RUNTIME`, ignores tag-only/inactive/retracted
  references, and fails closed (`Ambiguous: true`, empty tier) when an active
  matching reference has unknown exposure unless another active reference
  already proves `PUBLIC-DIRECT+REACHABLE`.

## Dependencies

Standard library (`strings`) and
`github.com/eshu-hq/eshu/go/internal/reducer/internetexposure` (for
`ExposureTier`, `ExposureAssessment`, `ExposureTierRank`, `HigherExposureTier`,
and `NormalizeOpenInternetPorts`).

## Telemetry

Pure derivation helpers; no runtime I/O, metrics, or logging. Callers wiring
`:ContainerImage` projection (#12458) own stage metrics and completion logs.
