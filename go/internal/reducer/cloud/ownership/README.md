# Cloud Resource Ownership Correlation

## Purpose

`reducer/cloud/ownership` implements `DomainCloudResourceOwnershipCorrelation`
(`cloud_resource_ownership_correlation`, issue #12462). It bridges observed AWS
ECR repositories (`aws_ecr_repository`) and AWS Lambda functions
(`aws_lambda_function`) to their owning Git `Repository` nodes using
deterministic, tiered derived provenance edges (`:DERIVED_OWNED_BY`), mirroring
admitted ECR ownership onto matching `:OciRegistryRepository` nodes when
present.

Exact `:BUILT_FROM` provenance (`internal/reducer/containerimage`) is never
modified or weakened.

## Correlation Tiers & Confidence

| Resource | Tier | `match_basis` | Confidence |
| --- | --- | --- | --- |
| ECR | 1 | `workflow_ecr_build_push_target` | `0.85` |
| ECR | 2 | `oci_repo_exact_built_from` | `0.85` |
| ECR | 3 | `iac_resource_declaration_exact` | `0.75` |
| ECR | 4 | `gitops_workload_image_bridge` | `0.70` |
| Lambda | 1 | `lambda_image_exact_built_from` | `0.90` |
| Lambda | 2 | `lambda_ecr_image_repo_owner` | `0.80` |
| Lambda | 2b | `workflow_lambda_deploy_target` | `0.80` |
| Lambda | 3 | `iac_resource_declaration_exact` | `0.75` |
| Lambda | 4 | `gitops_workload_image_bridge` | `0.70` |

Lambda Tier 2b (#12978) admits zip-packaged Lambdas from static GitHub Actions
`aws lambda update-function-code` deploy targets
(`ci.workflow_image_evidence` rows with `evidence_class =
workflow_deploy_target`, loaded through `WorkflowDeployTargetLookup`). A row
matches when its function name equals the Lambda's `:function:` ARN segment
(or name) and, when the workflow named an ARN account or a static `--region`,
those equal the Lambda's account and region. Bare-name rows carry no account,
so two repositories deploying the same name fail closed as `ambiguous`
(`tier2b_multiple_workflow_lambda_deploy_repos`) with no fallthrough. Admitted
edges stamp `evidence_refs` (sorted, at most 5 `<workflow_path>:<line>`
references). Exact image tiers 1-2 still win; Tier 2b precedes IaC Tier 3.
A truncated deploy-target lookup fails Lambda targets closed
(`lookup_truncated`).

## Fail-Closed Invariants

1. **Cross-tier consistency (ECR Tiers 1 & 2):** If both workflow build/push
   evidence and exact OCI `BUILT_FROM` evidence exist and disagree on
   `Repository.id`, correlation fails closed as `ambiguous`
   (`cross_tier_conflict`) with zero edges and no fallthrough.
2. **Tier ambiguity:** At every tier, `len(distinctRepos) > 1` fails closed as
   `ambiguous` with zero edges and no fallthrough to lower tiers.
3. **Third-party & cross-account image guard:** Rejects any image ref whose
   registry host is not `<account_id>.dkr.ecr.<region>.amazonaws.com`
   (including `docker.io`, `ghcr.io`, `gcr.io`, `*.pkg.dev`, `quay.io`,
   `mcr.microsoft.com`, `registry.k8s.io`, `public.ecr.aws`, bare library
   images, and foreign AWS account ECR URIs) as `rejected_negative` with zero
   edges.
4. **Shared GitOps control repo guard:** A `Repository` targeted by
   `DEPLOYS_FROM` from `>= 2` distinct `KubernetesGitOpsApplication`s deploying
   images from `>= 2` distinct private ECR repos or `>= 2` distinct
   `BUILT_FROM` app repos is rejected as `rejected_negative`
   (`shared_gitops_repo`) with zero edges. Missing or truncated per-repo
   profiles fail closed (`lookup_truncated`) with zero edges.
5. **Bounded lookup truncation guard:** Whenever workflow-image lookup or any
   graph evidence leg exceeds its safety cap (`limit + 1`), correlation fails
   closed (`rejected_negative` / `lookup_truncated`) with zero edges instead of
   admitting partial winners.
6. **Unconditional retract:** `Handle` retracts prior `DERIVED_OWNED_BY` edges
   for the scope unconditionally (even when zero targets remain in the new
   generation) before upserting surviving edges.

## Telemetry

- Metric: `eshu_dp_cloud_resource_ownership_links_total{resource_type,outcome,resolution_mode}`
- Span: `reducer.cloud_resource_ownership_correlation`
- Readiness retry class: `cloud_resource_ownership_nodes_not_ready` (non-counting)
