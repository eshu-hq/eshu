# CI/CD Run Fact Payloads (schema version 1)

This package holds the schema-version-1 typed payload structs for the
`ci_cd_run` fact family's seven fact kinds with a reducer decode seam, part
of the public `github.com/eshu-hq/eshu/sdk/go/factschema` Go module
(Contract System v1 §3.1).

## Kinds

| Fact kind | Go type | Required fields |
|---|---|---|
| `ci.run` | `Run` | `provider`, `run_id` |
| `ci.artifact` | `Artifact` | `provider`, `run_id` |
| `ci.environment_observation` | `EnvironmentObservation` | `provider`, `run_id` |
| `ci.deployment_event` | `DeploymentEvent` | `provider`, `deployment_id`, `environment`, `sha` |
| `ci.trigger_edge` | `TriggerEdge` | `provider`, `run_id` |
| `ci.step` | `Step` | `provider`, `run_id` |
| `ci.workflow_image_evidence` | `WorkflowImageEvidence` | `repository_id` |

`ci.deployment_event` is consumed by the reducer through a decode seam
(`DecodeCICDDeploymentEvent`,
`go/internal/reducer/schemadecode/factschema_decode_cicdrun.go`) and a `ci_cd_run_correlation`
attach step (`attachDeploymentEventsToRuns`,
`go/internal/reducer/cicdrun/ci_cd_run_correlation_deploy_events.go` — issue
#6061 moved this domain out of the flat reducer root into the `cicdrun`
family subpackage), but on a
different join key than the five `provider`+`run_id` kinds
(`WorkflowImageEvidence` joins on `repository_id`): a deployment carries no
`run_id`, so it joins by `sha` against each run's `CommitSHA` instead of the
`provider`+`run_id` key below. The winning event per run
(`classifyCICDDeploymentEventEnvironment`,
`go/internal/reducer/cicdrun/ci_cd_run_correlation_deploy_events.go`) supplies
the run correlation's `environment` (canonicalized via `environment.Canonical`)
and stamps `environment_evidence=deploy_event`.

Every required field on the five `provider`+`run_id`-keyed kinds above (`WorkflowImageEvidence` joins on `repository_id`) is a
reducer join-key segment: `provider` + `run_id` (+ `run_attempt`, which
defaults to `"1"` and stays optional) key the reducer's `cicdRunEvidence` map
(`go/internal/reducer/cicdrun/ci_cd_run_correlation_decode.go:CICDRunKeyFromParts`),
and `repository_id` is the sole key `attachWorkflowImagesToRuns`
(`go/internal/reducer/cicdrun/ci_cd_run_correlation_workflow_image.go`) uses to attach
workflow image evidence to a run. A fact missing its required field could
never join correctly under the pre-typing raw-map read, so the typed decode
seam now dead-letters it as a per-fact `input_invalid` quarantine instead of
silently producing an empty-string join key. `ci.deployment_event`'s required
fields (`provider`, `deployment_id`, `environment`, `sha`) are required
because GitHub's Deployments API always returns all four AND because `sha`
is this kind's own reducer join key — see `DeploymentEvent`'s own godoc.

## Additive run and deployment fields (eshu-sdk#110)

`Run` adds optional `workflow_id`, `workflow_path`, `triggering_actor`,
`head_commit` (`HeadCommit`: `sha`, `tree_id`, `timestamp`, `author_name`,
`committer_name`), `pull_requests` (`PullRequestRef`: `number`,
`provider_pull_request_id`, `url`, `head_ref`, `head_sha`, `base_ref`,
`base_sha`), and `referenced_workflows` (`ReferencedWorkflow`: `path`, `sha`,
`ref`). `Run` already carried `repository_id` and `provider_repository_id`.
`DeploymentEvent` adds optional `provider_repository_id` beside its existing
`repository_id`. `HeadCommit` omits the commit message and email addresses on
purpose. The reducer does not read the new fields yet. `ci.pipeline_definition`
stays untyped (see below).

## Deferred kinds

`ci.job`, `ci.pipeline_definition`, and `ci.warning` are emitted by the
collector (`go/internal/facts.CICDRunFactKinds()`) but have no reducer or
storage decode call today —
`go/internal/reducer/cicdrun/ci_cd_run_correlation.go`'s
`cicdRunCorrelationFactKinds()` does not even load
`ci.job`/`ci.pipeline_definition`. They are intentionally NOT typed here,
matching how other families (sbom_attestation, vulnerability_intelligence)
leave an emitted-but-unread kind typed only when its consumer lands.

## Two collector origins, one family

`Run`, `Artifact`, `EnvironmentObservation`, `TriggerEdge`, and `Step` are
emitted by the `ci_cd_run` collector's GitHub Actions provider path
(`go/internal/collector/cicdrun`) and consumed by the reducer's
`ci_cd_run_correlation` domain (`go/internal/reducer/cicdrun`, issue #6061).
`WorkflowImageEvidence` is emitted by a
DIFFERENT collector — the git collector's static workflow-file scanner
(`go/internal/collector/repo/git/workflow/image/facts.go`) — but shares the
`ci.workflow_image_evidence` fact kind and `ci_cd_run` schema version
(`facts.CICDSchemaVersion`), and the reducer's `ci_cd_run_correlation` domain
reads both origins together. It lives in this package because it is part of
the same reducer-consumed family, not because it shares a collector.

## Contract Rules

See the parent `sdk/go/factschema/README.md` for required-field derivation,
schema regeneration, and module compatibility rules.
