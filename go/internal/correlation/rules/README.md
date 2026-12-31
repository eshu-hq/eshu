# Correlation Rules

## Purpose

`correlation/rules` defines the declarative rule-pack schema and the fourteen
first-party rule packs Eshu ships for container, IaC, and CI/CD correlation
families, plus Terraform config-vs-state, AWS cloud-runtime, and multi-cloud
runtime drift. The
engine consumes these packs verbatim; the rules package owns no evaluation
logic, only schema definition and pack constructors.

## Where this fits in the pipeline

```mermaid
flowchart LR
  A["rules.RulePack\n(constructor)"] --> B["RulePack.Validate"]
  B --> C["engine.Evaluate\napply rules to candidates"]
  C --> D["admission.Evaluate\nconfidence + EvidenceRequirement gate"]
```

`rules` feeds the engine. It has no runtime state and depends only on the
standard library and `correlation/model` (for the finite-confidence check).

## Ownership boundary

- Owns: `RuleKind`, `EvidenceField`, `EvidenceSelector`,
  `EvidenceRequirement`, `Rule`, `RulePack`, and the per-family pack
  constructors.
- Does not own: candidate evaluation (`engine`), admission gating
  (`admission`), explain rendering (`explain`), or candidate types (`model`).

## Exported surface

Schema types (all in `schema.go`):

- `RuleKind` — `RuleKindExtractKey`, `RuleKindMatch`, `RuleKindAdmit`,
  `RuleKindDerive`, `RuleKindExplain`. `Validate()` rejects unknown values.
- `EvidenceField` — `EvidenceFieldSourceSystem`, `EvidenceFieldEvidenceType`,
  `EvidenceFieldScopeID`, `EvidenceFieldKey`, `EvidenceFieldValue`.
  `Validate()` rejects unknown values.
- `EvidenceSelector` — `Field EvidenceField`, `Value string`. `Validate()`
  requires a non-blank `Value`.
- `EvidenceRequirement` — `Name`, `MinCount`, `MatchAll []EvidenceSelector`.
  `Validate()` requires non-blank `Name`, positive `MinCount`, and at least
  one selector.
- `Rule` — `Name`, `Kind RuleKind`, `Priority`, `MaxMatches`. Engine sorts by
  `(Priority ascending, Name ascending)`. `MaxMatches` is required
  (`1..MaxRuleMatches`) on match rules and must be zero on every other kind.
- `RulePack` — `Name`, `MinAdmissionConfidence`, `RequiredEvidence`, `Rules`.
  `Validate()` requires `MinAdmissionConfidence` a finite number in `[0, 1]`,
  between one and `MaxRulesPerPack` rules, non-blank and unique rule names,
  unique requirement names, valid kinds, non-negative `Priority`, and the
  `MaxMatches` rule above.

First-party pack constructors (one per file):

- `AnsibleRulePack` — pack name `ansible`, `MinAdmissionConfidence` 0.76
- `ArgoCDRulePack` — pack name `argocd`, `MinAdmissionConfidence` 0.90
- `CloudFormationRulePack` — pack name `cloudformation`,
  `MinAdmissionConfidence` 0.79
- `DockerComposeRulePack` — pack name `docker_compose`,
  `MinAdmissionConfidence` 0.80
- `DockerfileRulePack` — pack name `dockerfile`, `MinAdmissionConfidence` 0.90
- `GitHubActionsRulePack` — pack name `github_actions`,
  `MinAdmissionConfidence` 0.82
- `HelmRulePack` — pack name `helm`, `MinAdmissionConfidence` 0.86
- `JenkinsRulePack` — pack name `jenkins`, `MinAdmissionConfidence` 0.84
- `KustomizeRulePack` — pack name `kustomize`, `MinAdmissionConfidence` 0.83
- `TerraformConfigRulePack` — pack name `terraform_config`,
  `MinAdmissionConfidence` 0.91
- `TerragruntRulePack` — pack name `terragrunt`, `MinAdmissionConfidence` 0.76
- `TerraformConfigStateDriftRulePack` — pack name
  `terraform_config_state_drift`, `MinAdmissionConfidence` 0.80
- `AWSCloudRuntimeDriftRulePack` — pack name `aws_cloud_runtime_drift`,
  `MinAdmissionConfidence` 0.85
- `MultiCloudRuntimeDriftRulePack` — pack name `multi_cloud_runtime_drift`,
  `MinAdmissionConfidence` 0.85

Aggregated entry points (in `container_rulepacks.go`):

- `ContainerRulePacks()` — returns the initial container correlation slice:
  `DockerfileRulePack`, `DockerComposeRulePack`, `GitHubActionsRulePack`,
  `JenkinsRulePack`, `HelmRulePack`, `ArgoCDRulePack`, `KustomizeRulePack`,
  `TerraformConfigRulePack`, `CloudFormationRulePack` (9 packs; excludes
  `TerragruntRulePack`, `AnsibleRulePack`, and the three drift packs).
- `FirstPartyRulePacks()` — returns all 14 shipped packs; adds
  `TerragruntRulePack`, `AnsibleRulePack`,
  `TerraformConfigStateDriftRulePack`,
  `AWSCloudRuntimeDriftRulePack`, and
  `MultiCloudRuntimeDriftRulePack` to the container slice.

See `doc.go` for the godoc contract.

## Dependencies

`go/internal/correlation/model` (shared candidate and state vocabulary, used by
`schema.go`) plus the standard library (`fmt`, `strings`).

## Telemetry

None. Schema and constructors only.

## Gotchas / invariants

- `RulePack.Validate` requires `MinAdmissionConfidence` a finite number in
  `[0, 1]` (NaN and infinities are rejected), at least one and at most
  `MaxRulesPerPack` rules, non-blank unique rule names, valid `RuleKind`,
  non-negative `Priority`, and `MaxMatches` in `[1, MaxRuleMatches]` on match
  rules only.
- `EvidenceRequirement.MinCount` must be positive (strictly `> 0`) and
  `MatchAll` must contain at least one selector (`schema.go:90`). `Validate`
  rejects whitespace-only selector `Value` strings.
- `MatchAll` semantics in `EvidenceRequirement`: ALL selectors must match a
  single evidence atom for it to count toward `MinCount`. One failing selector
  disqualifies the whole atom.
- A match rule can no longer leave `MaxMatches` unset: `Validate` rejects zero,
  so the engine's bound is always real. Non-match rules must keep it zero. The
  successor contract for new packs is `correlation/pack`.
- `ContainerRulePacks` and `FirstPartyRulePacks` return different sets. Do
  not assume callers use the same slice. `ContainerRulePacks` excludes
  `TerragruntRulePack`, `AnsibleRulePack`, and the three drift packs.
- Pack constructors return value types, not pointers. Each call produces a
  fresh independent pack.

## Extension points

- Add a new pack by implementing a new constructor function (one per file,
  matching the pattern of existing files) and adding it to
  `FirstPartyRulePacks` and, if appropriate, `ContainerRulePacks`.
- Add a new `RuleKind` constant to `schema.go`, add its case to
  `RuleKind.Validate`, and audit all engine/admission code that switches on
  `RuleKind` for the new kind.
- Add a new `EvidenceField` constant to `schema.go`, add its case to
  `EvidenceField.Validate` and to `admission.evidenceFieldValue`.

## Related docs

- `go/internal/correlation/engine/README.md` — consumes `RulePack`
- `go/internal/correlation/admission/README.md` — consumes
  `EvidenceRequirement` selectors
- `go/internal/correlation/README.md` — pipeline overview
- ADR: `docs/public/reference/relationship-mapping.md`
