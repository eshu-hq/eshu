# Terraform State Backend And Discovery Contract

## Purpose

`internal/tfstate` defines the host-owned Terraform state backend and
discovery contract: which state backends exist, how a repository's backend
configuration resolves to exact state candidates, how discovery merges
seed, graph, and local-file candidates, and the durable hashes that give
each candidate and state scope its identity.

The package is host-owned core logic: the workflow
coordinator, the tfstate planner, drift-overlay storage
(`internal/storage/postgres/tfstate`), and the git backend-warning path
import it. It carries no collector runtime, state-file parser, or provider
client. Raw state bytes are collected by the satellite Terraform-state
collector, which meets the host through facts, never through a Go import.

## Flow

```mermaid
flowchart LR
  CFG["collector-instance discovery config"] --> PARSE["ParseDiscoveryConfig"]
  FACTS["backend facts from git ingestion"] --> EVAL["EvaluateBackendConfig"]
  PARSE --> RES["DiscoveryResolver"]
  EVAL --> RES
  RES --> CAND["DiscoveryCandidate set"]
  CAND --> PLAN["tfstate planner work items"]
  CAND --> DRIFT["drift overlay scope join"]
```

## Exported Surface

- `BackendKind` (`BackendLocal`, `BackendS3`, `BackendTerragrunt`) and
  `StateKey` - the durable identity of one exact state source.
- `LocatorHash` and `ScopeLocatorHash` - the per-version candidate hash and
  the version-agnostic scope hash. They are different formulas on purpose;
  see the alignment contract below.
- `EvaluateBackendConfig` and `EvaluateBackendStateKeys` - resolve parsed
  backend blocks to exact candidates (evaluating variable defaults, locals,
  scoped `*.tfvars`/`*.tfvars.json` `tfvars_scalar_values`, and Terragrunt inputs), reporting
  `BackendExpressionWarning` values for expressions that cannot resolve, plus
  `ExtractScopeContext`, `CanonicalEnvironment`, and `ParseS3BucketFromLocator`
  for normalized account, environment, and bucket context extraction.
- `DiscoveryConfig`, `DiscoverySeed`, `DiscoveryBackendFilter`,
  `LocalStateCandidateRef`, and `ParseDiscoveryConfig` - the typed
  discovery configuration parsed from collector-instance JSON.
- `DiscoveryCandidate`, `DiscoveryQuery`, `DiscoveryResolver`,
  `BackendFactReader`, `GitReadinessChecker`, and
  `PriorSnapshotMetadataReader` - candidate discovery over stored backend
  facts, with `WaitingOnGitGenerationError` /
  `IsWaitingOnGitGeneration` for repositories whose git generation is not
  yet readable.
- `CandidatePlanningID` - the stable per-candidate planning identity.
- `TerragruntRemoteStateCandidate` - resolves one Terragrunt
  `remote_state` row to its underlying backend candidate.
- `ClassifyWarning` - the operator severity contract for persisted warning
  kinds, delegated to `internal/tfstatewarning`.
- `NewDiscoveryMetrics` - the discovery candidate counter.

## Invariants

- `ScopeLocatorHash` digests only backend kind and locator and must stay
  byte-aligned with `scope.NewTerraformStateSnapshotScope`. If the formulas
  diverge, the drift resolver rejects every intent with
  `ErrNoConfigRepoOwnsBackend`. `locator_hash_scope_alignment_test.go`
  pins the alignment.
- `LocatorHash` also digests the S3 version id, so two versions of one
  state file plan as distinct work. Never substitute one hash for the
  other.
- Discovery only yields exact sources: relative local paths, prefix-only
  S3 keys, and unresolved backend expressions produce warnings or no
  candidate, never an under-constrained read.
- Hashes and candidate locators never expose bucket names, object keys, or
  local paths in telemetry labels.

## Telemetry

`NewDiscoveryMetrics` registers
`eshu_dp_tfstate_discovery_candidates_total{source}` for resolved candidate
counts by discovery source.
