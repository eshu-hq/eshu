# Correlation Rules

## Purpose

`correlation/rules` defines the `RulePack` schema and ships the fourteen
first-party correlation rule packs as embedded `correlation-pack/v1` YAML
documents (`packs/*.yaml`). Each pack is decoded strictly via `pack.Decode`
and projected into a `RulePack` carrying its decoded `Declarative *pack.Pack`
for execution by `correlation/engine` through `correlation/pack/evaluator`.

## Where this fits in the pipeline

```mermaid
flowchart LR
  A["packs/*.yaml\n(embedded correlation-pack/v1)"] --> B["pack.Decode\n(LoadPack)"]
  B --> C["PackToRulePack\nRulePack + Declarative *pack.Pack"]
  C --> D["engine.Evaluate\npack/evaluator execution"]
```

`rules` owns no evaluation logic or runtime state; it depends only on the
standard library, `correlation/model`, `correlation/pack`, and Layer 0 drift
contract constants.

## Ownership boundary

- Owns: `RuleKind`, `EvidenceField`, `EvidenceSelector`,
  `EvidenceRequirement`, `Rule`, `RulePack`, the embedded `packs/*.yaml`
  corpus (`EmbeddedPacks`), `LoadPack`, `PackToRulePack`, and the fourteen
  first-party pack accessors and drift pack/rule constants.
- Does not own: candidate evaluation (`engine` / `pack/evaluator`), admission
  gating (`admission`), explain rendering (`explain`), or candidate types
  (`model`).

## Exported surface

Schema types (`schema.go`):

- `RuleKind` — `RuleKindExtractKey`, `RuleKindMatch`, `RuleKindAdmit`,
  `RuleKindDerive`, `RuleKindExplain`. `Validate()` rejects unknown values.
- `EvidenceField` — `EvidenceFieldSourceSystem`, `EvidenceFieldEvidenceType`,
  `EvidenceFieldScopeID`, `EvidenceFieldKey`, `EvidenceFieldValue`.
- `EvidenceSelector`, `EvidenceRequirement`, `Rule`, `RulePack` (with
  `Declarative *pack.Pack`). `RulePack.Validate()` checks bounds, unique names,
  and delegates to `Declarative.Validate()` when present.

Embedded YAML loader (`loader.go`):

- `EmbeddedPacks` — `embed.FS` holding `packs/*.yaml` (14 packs).
- `LoadPack(name string) (pack.Pack, error)` — reads and strictly decodes one
  embedded YAML pack via `pack.Decode`.
- `PackToRulePack(p pack.Pack) (RulePack, error)` — projects a validated
  `pack.Pack` into a `RulePack` with `Declarative` set.

First-party pack accessors (`container_rulepacks.go`, drift constant files):

- `DockerfileRulePack`, `DockerComposeRulePack`, `GitHubActionsRulePack`,
  `JenkinsRulePack`, `HelmRulePack`, `ArgoCDRulePack`, `KustomizeRulePack`,
  `TerraformConfigRulePack`, `TerragruntRulePack`, `AnsibleRulePack`,
  `CloudFormationRulePack`, `TerraformConfigStateDriftRulePack`,
  `AWSCloudRuntimeDriftRulePack`, `MultiCloudRuntimeDriftRulePack`.
- `ContainerRulePacks()` — returns the 9 container/deployment packs.
- `FirstPartyRulePacks()` — returns all 14 shipped packs.

See `doc.go` for the godoc contract.

## Dependencies

`go/internal/correlation/model`, `go/internal/correlation/pack`,
`go/internal/contract/drift/tf`, and the standard library (`embed`, `fmt`,
`path`, `strings`).

## Telemetry

None. Schema, embedded YAML loading, and pack projection only.

## Gotchas / invariants

- All 14 shipped packs are authored in `packs/*.yaml` (`api_version:
  correlation-pack/v1`) with `tie_policy: abstain_ambiguous`,
  `truth_ceiling: derived`, and registered graph edge types / labels. No
  hardcoded Go `RulePack` literals belong in this package.
- `RulePack.Validate` rejects NaN/infinite thresholds, duplicate rule or
  requirement names, zero `MaxMatches` on match rules, and invalid embedded
  `Declarative` packs.
- `ContainerRulePacks` (9 packs) and `FirstPartyRulePacks` (14 packs) return
  different slices in deterministic order.
- Every embedded YAML pack must pass all six cells of
  `eshu-conformance correlation-dsl`.

## Extension points

- Add a new first-party pack by adding a `correlation-pack/v1` YAML file under
  `packs/`, verifying it with `eshu-conformance correlation-dsl`, and wiring
  its accessor in `container_rulepacks.go`.

## Related docs

- `go/internal/correlation/pack/README.md` — `correlation-pack/v1` schema
- `go/internal/correlation/engine/README.md` — evaluates `RulePack`
- `go/internal/correlation/admission/README.md` — confidence and evidence gates
- `go/internal/correlation/README.md` — pipeline overview
