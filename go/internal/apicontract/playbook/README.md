# Playbook

## Purpose

The pure deterministic query-playbook catalog, types, validation, and
parameter resolver. A playbook is a machine-readable, bounded description of a
common starter-prompt or cookbook workflow -- it names the ordered first-class
tool calls, their bounded parameters, the expected truth and evidence per step,
optional drilldowns, and declared failure modes -- so a caller or CLI surface
can reach an [answer packet](../../../../docs/public/reference/answer-packets.md)
without guessing a tool, skipping a bound, or inventing a parameter. See
[docs/public/reference/assistant-guidance.md](../../../../docs/public/reference/assistant-guidance.md#query-playbooks)
for the external contract.

## Ownership boundary

Owns `Definition` and its `Resolve`/`Validate` methods, the versioned catalog
(`Catalog`, `CatalogVersions`, `Lookup`, `ToolNames`, `Summary`), the
parameter-binding types and constructors (`Input`, `InputType`, `Param`,
`ParamSource`, `InputParam`, `LimitParam`, `ConstStringParam`, `BoolParam`,
`ResolveParams`), the raw-Cypher-tool guard (`IsRawCypherTool`), and the
static capability support declaration (`Support`).

Does not own HTTP route handling or transport dispatch (served by `eshu-api`),
nor the shared capability registry or truth-envelope vocabulary (owned by the
parent `go/internal/apicontract` package).

## Layout

- `definition.go` -- `Definition`, `Input`, `InputType`, `Param`,
  `ParamSource`, `Drilldown`, `Step`, `FailureMode`, `VersionRef`, `Summary`,
  `ResolvedCall`, `ResolvedPlaybook`, `Definition.Resolve`, `ResolveParams`,
  catalog helpers (`ToolNames`, `CatalogVersions`, `Lookup`), and parameter
  constructors (`InputParam`, `LimitParam`, `ConstStringParam`, `BoolParam`).
- `validate.go` -- `IsRawCypherTool`, `Definition.Validate`,
  `Param.ValidateSingleSource`, and step/input validation helpers.
- `catalog.go` -- `Catalog` and the core playbooks (service story, repository
  code-topic, documentation truth) plus shared param/failure-mode builders.
- `catalog_demo.go` -- demo first-five-questions playbooks
  (`demoDeploymentToCloudResourcePlaybook`, `demoDependencyCrossRepoPlaybook`,
  `demoObservabilityToWorkloadPlaybook`).
- `catalog_second_wave.go` -- second-wave playbooks (incident context,
  supply-chain impact, secrets/IAM posture, incremental freshness, hosted
  onboarding governance, change-surface source investigation).
- `catalog_third_wave.go` -- query-to-context playbooks bridging semantic
  search into bounded readbacks.
- `capabilities.go` -- `Support`, the static exact-truth capability support
  declaration for playbooks.
- `definition_test.go`, `expansion_test.go` -- static catalog, validation,
  determinism, and answer-experience contract tests.

## Dependencies

- Parent `go/internal/apicontract` for truth levels, profiles, capability
  support, and `AnswerTruthClass`.
- Standard library only; no `net/http`, Postgres, or graph backend imports.

## Telemetry

None. The package resolves static in-memory definitions without I/O.

## Related docs

- [docs/public/reference/assistant-guidance.md](../../../../docs/public/reference/assistant-guidance.md#query-playbooks)
- [docs/public/reference/answer-packets.md](../../../../docs/public/reference/answer-packets.md)
- [docs/public/reference/assistant-guidance.md](../../../../docs/public/reference/assistant-guidance.md#query-playbooks)
