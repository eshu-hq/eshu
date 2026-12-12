# Package working (`repository/working`)

Implements `GET /api/v0/repositories/{repo_id}/working-context` (#12645): a
bounded working context for one repository that coding harnesses can load on
any repository, hub repositories included. `repository.Handler.Mount` mounts it
beside the deployed-infrastructure route, under the shared
`platform_impact.context_overview` capability.

## Contract

- **Size.** The serialized body is always smaller than `MaxResponseBytes`
  (10,240 bytes) with or without the `{data, truth, error}` envelope.
  `boundStrings` cuts ids and names to 128 bytes and labels to 64 bytes on rune
  boundaries (`budget.strings_truncated`). `fitBudget` then measures the
  envelope form with the same encoder `querycontract.WriteJSON` uses, and drops
  trailing items from the longest list until it fits 9,728 bytes
  (`budget.byte_budget_trimmed`, section `truncated`). Totals, counts, and
  risk never change under trimming. If a response still does not fit, the
  route answers 500 instead of writing it.
- **Sections.** `gitops_controllers` (cap 8), `platform_providers` (cap 6),
  `ci_cd_dependencies` (cap 5), `package_and_tf_deps` (cap 6). Each holds one
  item per related repository, with `direction` (`outgoing`, `incoming`,
  `both`), sorted `relationship_types`, and up to three `evidence_types`. Items
  with edges both ways lead; then the section's named direction (incoming for
  controllers, outgoing for the dependency sections); then name and id.
  `total` is the exact distinct-repository count before the cap, and
  `total_exact` is false only when a relationship scan hit
  `RelationshipScanLimit` (2,000 distinct repositories per direction).
- **Classification** (`classifyEdge`, evidence before type):
  1. `CORRELATES_DEPLOYABLE_UNIT` is always GitOps.
  2. A CI evidence kind (GitHub Actions or Jenkins, pinned to the
     `relationships.EvidenceKind` constants by test), a CI `source_tool`, or a
     `github_actions_`/`jenkins_` evidence type is CI/CD. This catches both
     live spellings of the reusable-workflow evidence type.
  3. Otherwise `DEPLOYS_FROM`, `DISCOVERS_CONFIG_IN`, and
     `PROVISIONS_DEPENDENCY_FOR` are GitOps; `DEPENDS_ON`, `USES_MODULE`, and
     `READS_CONFIG_FROM` are packages and Terraform modules.
  4. Anything else counts in `other_relationships_count`.
- **Platform.** Crossplane providers and consumers come from the Claim to XRD
  `SATISFIED_BY` path (`K8sResource` claims, `CrossplaneXRD` nodes, repositories
  bound through `REPO_CONTAINS`/`CONTAINS`), the shape
  `impact/blast_radius.go` traverses. Providers list before consumers, with
  `role`, `xrd_count`, and `claim_count`.
- **Environments.** Three sources, merged by `environment.Canonical`:
  `WorkloadInstance.environment` for workloads the repository defines, the
  repository's own deployment evidence (`HAS_DEPLOYMENT_EVIDENCE` to
  `TARGETS_ENVIRONMENT`), and evidence other repositories hold that targets it.
  Alias spellings of one environment have their counts summed. `?environment=`
  (at most 128 characters, canonicalized) narrows only this section.
- **Reverse dependents.** `reverse_dependents_count` counts distinct
  repositories with an incoming edge of the eight dependency types (the context
  route's consumers). It is an aggregate, so it stays exact past the scan limit.
  `reverse_dependents_sample` lists up to five.
- **Risk.** `riskTier` reads `risk_signals`; the first matching row wins:

  | Tier | Rule |
  | --- | --- |
  | `critical` | reverse_dependents >= 100, or reverse_dependents >= 25 with gitops_targets >= 25 or platform_consumers >= 10 |
  | `high` | reverse_dependents >= 25, gitops_targets >= 25, platform_consumers >= 10, or reverse_dependents >= 10 with environments >= 5 |
  | `medium` | reverse_dependents >= 5, gitops_targets >= 5, platform_consumers >= 1, or environments >= 3 |
  | `low` | otherwise |

  `gitops_targets` counts GitOps items with an outgoing edge; `environments` is
  the unfiltered canonical count.

## Reads and access

Nine graph reads, all anchored on `(r:Repository {id: $repo_id})`: the
repository lookup, then eight independent reads run concurrently
(`loadGraphFacts`). Each writes its own result slot, and the first error in
fixed read order fails the request with a `ReadError` naming the stage. Every
read that names another repository carries the caller's grant predicate before
its `LIMIT`, so scoped callers never see an ungranted repository in items or
counts. An empty grant answers 404 with zero graph reads, and an ungranted
`{repo_id}` answers 404. Errors use the sibling repository route contract:
plain `{error, detail}` bodies, and `tracing.WriteGraphReadError` for 503/504.

## Telemetry

Span `query.repository_working_context` (`telemetry.SpanQueryRepositoryWorkingContext`)
with `eshu.outcome`, `eshu.read_stage` on read failures, `eshu.response_bytes`,
`eshu.reverse_dependents`, `eshu.risk_tier`, `eshu.relationship_scan_truncated`,
and `eshu.byte_budget_trimmed`. Package-local metrics
`eshu_dp_query_repo_working_context_duration_seconds` (closed `outcome`: `ok`,
`invalid_request`, `not_found`, `unsupported_capability`, `backend_unavailable`,
`query_error`, `budget_exceeded`) and
`eshu_dp_query_repo_working_context_errors_total` (closed `reason`, the non-ok
outcomes). A scan that hits its limit also logs a structured warning.
