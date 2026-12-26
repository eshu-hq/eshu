# Replatforming Runbook And AWS-to-Azure Walkthrough

Replatforming turns Eshu's code-to-cloud context graph into review-ready
Terraform import candidates and provider-neutral migration packets without
Eshu ever touching your cloud.

The workflow has five stages: **observe → compare → plan → review → apply
externally**. Eshu owns observe, compare, and plan. Review is a human gate.
Apply happens outside Eshu, under operator control.

For setup, read [Index Repositories](../use/index-repositories.md) and
[Connect MCP](../reference/mcp-reference.md). Exact contracts live in
[MCP Reference](../reference/mcp-reference.md) and
[HTTP IaC, Content, And Infra Routes](../reference/http-api/iac-content-infra.md).

## Hard Boundaries

These boundaries hold at every stage:

- Eshu **never** runs Terraform, `terraform import`, `terraform apply`, or any
  cloud mutation, and never writes to your repositories or state files.
- Eshu **never** promotes a provider observation or raw tag to ownership truth
  without reducer-owned evidence. Credential-like tag values are redacted as
  `[REDACTED]` and recorded in `safety_gate.redactions`.
- Every management, import-plan, and replatforming-plan response is read-only,
  requires `local_authoritative` or higher (`501 unsupported_capability` on
  lower profiles), caps at `derived` truth, carries a `safety_gate`, and
  returns refused candidates with explicit refusal reasons.

## Prerequisites And Scoping

Confirm before starting:

1. **AWS cloud collection** has run against a live, read-only account (the
   retired offline fixture mode does not exist in the extracted
   `eshu-hq/eshu-collector-aws-cloud` satellite). See
   [AWS Cloud Collector](../services/collector-aws-cloud.md) and
   [AWS Collector Scanner Coverage](../services/collector-aws-cloud-scanners.md).
2. **Terraform config and state collection** have run so Eshu can distinguish
   managed from unmanaged resources. See
   [Terraform State Collector](../services/collector-terraform-state.md).
3. **Reducer drift findings** have materialized (`truth.freshness.state` is not
   `building`, `stale`, or `unavailable`; see
   [Collector And Reducer Readiness](../reference/collector-reducer-readiness.md)).

Every list and plan call requires `scope_id` (for example
`aws:123456789012:us-east-1:lambda`) **or** a 12-digit `account_id` (plus
optional `region` and `finding_kinds`: `orphaned_cloud_resource`,
`unmanaged_cloud_resource`, `unknown_cloud_resource`,
`ambiguous_cloud_resource`). `limit` defaults to `100` (max `500`); page via
`offset` until `truncated` is `false`. Single-resource calls require full `arn`
(or `resource_id` as an ARN alias).

## Stage 1 — Observe: Inventory

| Goal | MCP tool | HTTP route |
| --- | --- | --- |
| Unmanaged cloud resources | `find_unmanaged_resources` | `POST /api/v0/iac/unmanaged-resources` |
| Active AWS runtime drift | `list_aws_runtime_drift_findings` | `POST /api/v0/aws/runtime-drift/findings` |
| Authoritative IaC inventory | — | `GET /api/v0/iac/resources` |

`find_unmanaged_resources` returns grouped `finding_groups`, `safety_summary`,
and `findings` (`management_status`, `confidence`, matched Terraform addresses,
`service_candidates`, `environment_candidates`, `missing_evidence`,
`warning_flags`, `safety_gate`). `list_aws_runtime_drift_findings` adds
`outcome` (`exact`, `derived`, `ambiguous`, `stale`, `unknown`) and
`promotion_outcome` (`not_promoted` or `rejected` — a `rejected` finding must
never drive automation).

## Stage 2 — Compare: Management Status

| Goal | MCP tool | HTTP route |
| --- | --- | --- |
| Single resource status and gate | `get_iac_management_status` | `POST /api/v0/iac/management-status` |
| Grouped evidence explanation | `explain_iac_management_status` | `POST /api/v0/iac/management-status/explain` |

| Status | Meaning |
| --- | --- |
| `managed_by_terraform` | Matched to Terraform config and state. |
| `terraform_state_only` | In Terraform state with no resolved config owner. |
| `terraform_config_only` | In Terraform config, not observed in state. |
| `cloud_only` | Observed in cloud with no Terraform ownership; import candidate. |
| `managed_by_other_iac` | Managed by non-Terraform IaC. |
| `ambiguous_management` / `unknown_management` / `stale_iac_candidate` | Conflicting, insufficient, or stale evidence; review required. |

## Stage 3 — Plan: Import Candidates

Call `propose_terraform_import_plan`
(`POST /api/v0/iac/terraform-import-plan/candidates`) to generate read-only
import candidates:

- **`ready`** candidates carry `terraform_resource_type`, `import_id`,
  `suggested_resource_address`, HCL `import_block`, `destination_hint`
  (matched module path, config file, or `operator_selected_target`), and
  `configuration_shape` (`module_shaped` or `flat_starter`), plus a combined
  `terraform_import_plan` artifact. Currently emitted for safety-approved
  `cloud_only` resources in supported families (`aws_s3_bucket`,
  `aws_lambda_function`).
- **`refused`** candidates carry `refusal_reasons` (`security_review_required`,
  `management_status_not_importable`, `unsupported_resource_type`,
  `missing_provider_import_id`), counted in `ready_count`/`refused_count`.

Pair candidate lists with `trace_resource_to_code` and `find_blast_radius` to
sequence migration waves by impact (`service_candidates` and
`environment_candidates` are candidates, not promoted ownership).

## Stage 4 & 5 — Human Review And External Apply

Every finding and candidate carries a `safety_gate`:

- `outcome`: `read_only_allowed` or `security_review_required` (`read_only` is
  always `true`).
- `review_required`: `true` for ambiguous/unknown/stale statuses or findings
  flagged `security_sensitive_resource`, `ambiguous_ownership`,
  `insufficient_coverage`, or `stale_iac_evidence` (adding
  `terraform_import_plan` to `refused_actions`).
- `audit_expectation`: log caller, scope, route, finding ID, and safety outcome
  without resource secrets.

Before running Terraform externally, a human must verify `management_status`,
`evidence_groups`, `missing_evidence`, `warning_flags`, `truth.freshness.state`,
and target module placement, then run `terraform plan` and apply outside Eshu.
Eshu observes the result on the next collection cycle.

## Worked Walkthrough: AWS To Azure With `compose_replatforming_plan`

`compose_replatforming_plan` (`POST /api/v0/replatforming/plans`, contract
`v1`) turns observed AWS drift findings into one provider-neutral migration
packet that an assistant (such as Claude Code) uses to draft `azurerm_*`
Terraform modules. Azure is the migration target — no Azure collection is
required (though the gated Azure collector exists; see
[Azure Cloud Collector Contract](../reference/azure-cloud-collector-contract.md)).

### 1. Start local Compose and ingest facts

Start Neo4j Compose from [eshu-deploy](https://github.com/eshu-hq/eshu-deploy)
(Compose enables auth with `ESHU_AUTO_GENERATE_API_KEY` by default; export a
key up front):

```bash
export ESHU_API_KEY="demo-api-key"
docker compose -f compose/docker-compose.yaml up -d
```

Index your Terraform config repository, run `eshu-collector-terraform-state`
against your `.tfstate` (or fixtures under `tests/fixtures/`), and run
`eshu-collector-aws-cloud` against a tightly scoped read-only AWS account
(for example one region with `s3`, `lambda`, `ec2`). Wait for reducer drift
findings to materialize.

### 2. Compose the provider-neutral packet

```bash
curl -sS -X POST http://localhost:8080/api/v0/replatforming/plans \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer ${ESHU_API_KEY}" \
  -d '{"scope_kind":"account","account_id":"123456789012","limit":100}' | jq '.'
```

The `ReplatformingPlan` packet includes:

- **`items`**: provider-neutral `source_state` (`exact`, `derived`, `partial`,
  `ambiguous`, `stale`, `unavailable`, `unsupported`, `unknown`, `rejected`),
  AWS `management_status`, `confidence`, `owner_candidates`, `source_layers`,
  `safety_gate`, and `import_candidate` (`ready` or `refused`).
- **`waves`**: deterministic phases ordered early-safe → review → blocked-last.
- **`blast_radius_groups`**: dependency and risk groupings.
- **`non_goals`** and **`limitations`**: fixed read-only boundaries.

### 3. Generate `azurerm_*` Terraform with an assistant

Hand wave 1 (early-safe) `ready` items to your assistant. Note that
`import_candidate.import_block` is an **AWS** import block; for a greenfield
Azure target, ask the assistant to emit `azurerm_*` resource definitions (not
Azure import blocks) and skip refused items with their refusal reasons:

| AWS resource | Illustrative Azure target |
| --- | --- |
| `aws_s3_bucket` | `azurerm_storage_account` + `azurerm_storage_container` |
| `aws_lambda_function` | `azurerm_linux_function_app` / `azurerm_function_app` |
| `aws_dynamodb_table` | `azurerm_cosmosdb_table` |
| `aws_rds_instance` | `azurerm_postgresql_flexible_server` / `azurerm_mssql_server` |
| `aws_sqs_queue` | `azurerm_servicebus_queue` |

Review every generated module (naming, regions, SKUs, identity) and run
`terraform plan`/`apply` externally.

## Starter Prompts

- "List unmanaged AWS resources for account `123456789012` in `us-east-1`,
  group by finding kind, and show the safety summary."
- "Show active AWS runtime drift findings for account `123456789012`, page
  until complete, and report how many promotions were rejected."
- "Propose Terraform import candidates for account `123456789012` in
  `us-east-1`, reporting ready count, refused count, and each refusal reason."
- "Get and explain the IaC management status and safety gate for ARN
  `arn:aws:s3:::my-bucket` in account `123456789012`."
- "Compose a re-platforming plan for AWS account `123456789012`, summarizing
  waves, blast-radius groups, ready count, and refused candidates."
