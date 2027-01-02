# Correlation Rules

## Purpose

`correlation/rules` embeds the thirteen first-party correlation rule packs as
`correlation-pack/v1` YAML documents (`packs/*.yaml`) and exposes their
`pack.Pack` accessors plus drift pack and rule-name constants. Each pack is
decoded strictly via `pack.Decode` for direct execution by `correlation/engine`
through `correlation/pack/evaluator`.

## Where this fits in the pipeline

```mermaid
flowchart LR
  A["packs/*.yaml\n(embedded correlation-pack/v1)"] --> B["pack.Decode\n(LoadPack)"]
  B --> C["engine.Evaluate\npack/evaluator execution"]
```

`rules` owns no evaluation logic or runtime state; it depends only on the
standard library, `correlation/pack`, and Layer 0 drift contract constants.

## Ownership boundary

- Owns: the embedded `packs/*.yaml` corpus (`EmbeddedPacks`), `LoadPack`, and
  the thirteen first-party `pack.Pack` accessors and drift pack/rule constants.
- Does not own: candidate evaluation (`engine` / `pack/evaluator`), admission
  gating and structural evidence requirements (`admission`), explain rendering,
  or candidate types (`model`).

## Exported surface

Embedded YAML loader (`embedded.go`):

- `EmbeddedPacks` — `embed.FS` holding `packs/*.yaml` (13 packs).
- `LoadPack(name string) (pack.Pack, error)` — reads and strictly decodes one
  embedded YAML pack via `pack.Decode`.

First-party `pack.Pack` accessors and drift constants (`container_rulepacks.go`,
`aws_cloud_runtime_drift.go`, `multi_cloud_runtime_drift.go`,
`terraform_config_state_drift.go`):

- `DockerfileRulePack`, `DockerComposeRulePack`, `GitHubActionsRulePack`,
  `JenkinsRulePack`, `HelmRulePack`, `ArgoCDRulePack`, `KustomizeRulePack`,
  `TerraformConfigRulePack`, `TerragruntRulePack`, `AnsibleRulePack`,
  `CloudFormationRulePack`, `TerraformConfigStateDriftRulePack`,
  `MultiCloudRuntimeDriftRulePack` (unified across AWS, GCP, and Azure).
- Drift pack-name and rule-name constants referenced by telemetry and tests.

See `doc.go` for the godoc contract.

## Dependencies

`go/internal/correlation/pack`, `go/internal/contract/drift/tf`, and the
standard library (`embed`, `fmt`, `path`, `strings`).

## Telemetry

None. Embedded YAML loading and constant declarations only.

## Gotchas / invariants

- All 13 shipped packs are authored in `packs/*.yaml` (`api_version:
  correlation-pack/v1`) with `tie_policy: abstain_ambiguous`,
  `truth_ceiling: derived`, and registered graph edge types / labels.
- Every embedded YAML pack must pass all six cells of
  `eshu-conformance correlation-dsl`.

## Extension points

- Add a new first-party pack by adding a `correlation-pack/v1` YAML file under
  `packs/`, verifying it with `eshu-conformance correlation-dsl`, and wiring
  its accessor in `container_rulepacks.go`.

## Related docs

- `go/internal/correlation/pack/README.md` — `correlation-pack/v1` schema
- `go/internal/correlation/engine/README.md` — evaluates `pack.Pack`
- `go/internal/correlation/admission/README.md` — confidence and evidence gates
- `go/internal/correlation/README.md` — pipeline overview
