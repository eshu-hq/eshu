// mockApiCloudDriftFixtures.ts — Synthetic reducer rows behind the /cloud-drift
// Playwright mocks (#12733). Every identity here is fake: the AWS account is
// the documentation account 123456789012 and every name carries a demo- prefix.
//
// AWS rows follow go/internal/query/iac/management.go ManagementFindingRow plus
// the AWSRuntimeDriftFindingRow outcome fields; multi-cloud rows follow
// packet.CloudRuntimeDriftFindingView; import candidates follow
// import_plan.go terraformImportPlanCandidate. Each AWS row also carries the
// candidate the import-plan read derives for it, so the mock never has to
// re-implement the Go import classifier.

type Wire = Readonly<Record<string, unknown>>;

export const MOCK_AWS_ACCOUNT = "123456789012";
export const MOCK_AWS_REGION = "us-east-1";
export const MOCK_AWS_SCOPE = `aws:${MOCK_AWS_ACCOUNT}:${MOCK_AWS_REGION}`;
export const MOCK_GCP_SCOPE = "gcp:demo-project";
export const MOCK_AZURE_SCOPE = "azure:demo-subscription";

const GENERATION = "generation:demo-runtime-2026-12-01";
const AWS_SOURCE = "reducer/aws_cloud_runtime_drift";
const MULTI_SOURCE = "reducer/multi_cloud_runtime_drift";

const READ_ONLY_REFUSALS = ["terraform_apply", "terraform_import", "cloud_mutation"];

function gate(outcome: string, warnings: readonly string[] = []): Wire {
  return {
    audit_expectation: "read-only drift evidence; record any follow-up change in a reviewed plan",
    outcome,
    read_only: true,
    refused_actions: READ_ONLY_REFUSALS,
    review_required: outcome !== "approved",
    ...(warnings.length > 0 ? { warnings } : {}),
  };
}

function atom(id: string, type: string, key: string, value: string): Wire {
  return {
    confidence: 1,
    evidence_type: type,
    id,
    key,
    provenance_only: false,
    scope_id: MOCK_AWS_SCOPE,
    source_system: AWS_SOURCE,
    value,
  };
}

/** One AWS management finding row plus the import candidate derived from it. */
export interface MockAwsFinding {
  readonly row: Wire;
  readonly candidate: Wire;
}

const BATCH_ROLE_ARN = `arn:aws:iam::${MOCK_AWS_ACCOUNT}:role/demo-batch-runner`;
const ARTIFACT_BUCKET_ARN = "arn:aws:s3:::demo-orphaned-artifacts";
const EDGE_LB_ARN = `arn:aws:elasticloadbalancing:${MOCK_AWS_REGION}:${MOCK_AWS_ACCOUNT}:loadbalancer/app/demo-edge/0a1b2c3d4e5f6a7b`;
const WORKER_TASK_ARN = `arn:aws:ecs:${MOCK_AWS_REGION}:${MOCK_AWS_ACCOUNT}:task-definition/demo-worker:12`;

function awsRow(fields: Wire): Wire {
  return {
    account_id: MOCK_AWS_ACCOUNT,
    generation_id: GENERATION,
    provider: "aws",
    region: MOCK_AWS_REGION,
    scope_id: MOCK_AWS_SCOPE,
    source_system: AWS_SOURCE,
    ...fields,
  };
}

export const MOCK_AWS_FINDINGS: readonly MockAwsFinding[] = [
  {
    row: awsRow({
      arn: BATCH_ROLE_ARN,
      confidence: 0.92,
      evidence: [
        atom("atom:demo-batch-runner:cloud", "aws_cloud_resource", "arn", BATCH_ROLE_ARN),
        atom("atom:demo-batch-runner:tag", "aws_raw_tag", "team", "demo-platform"),
        atom("atom:demo-batch-runner:gap", "terraform_state_coverage_gap", "state_match", "none"),
      ],
      finding_kind: "unmanaged_cloud_resource",
      id: "finding:aws:demo-batch-runner",
      management_status: "cloud_only",
      outcome: "exact",
      promotion_outcome: "not_promoted",
      promotion_reason: "read-only finding; import requires a reviewed plan",
      recommended_action: "import_into_terraform",
      resource_id: "demo-batch-runner",
      resource_type: "aws_iam_role",
      safety_gate: gate("approved"),
    }),
    candidate: {
      account_id: MOCK_AWS_ACCOUNT,
      arn: BATCH_ROLE_ARN,
      cloud_resource_type: "aws_iam_role",
      configuration_shape: "minimal_resource_block",
      destination_hint: "add to the IAM module that owns batch roles",
      finding_id: "finding:aws:demo-batch-runner",
      id: "import-candidate:demo-batch-runner",
      import_block:
        'import {\n  to = aws_iam_role.demo_batch_runner\n  id = "demo-batch-runner"\n}',
      import_id: "demo-batch-runner",
      provider: "aws",
      provider_hint: { source: "hashicorp/aws" },
      region: MOCK_AWS_REGION,
      safety_gate: gate("approved"),
      status: "ready",
      suggested_resource_address: "aws_iam_role.demo_batch_runner",
      terraform_resource_type: "aws_iam_role",
    },
  },
  {
    row: awsRow({
      arn: ARTIFACT_BUCKET_ARN,
      confidence: 0.81,
      evidence: [
        atom(
          "atom:demo-orphaned-artifacts:state",
          "terraform_state_resource",
          "address",
          "aws_s3_bucket.artifacts",
        ),
        atom(
          "atom:demo-orphaned-artifacts:config",
          "terraform_config_resource",
          "address",
          "absent",
        ),
      ],
      finding_kind: "orphaned_cloud_resource",
      id: "finding:aws:demo-orphaned-artifacts",
      management_status: "terraform_state_only",
      matched_terraform_state_address: "aws_s3_bucket.artifacts",
      outcome: "stale",
      promotion_outcome: "rejected",
      promotion_reason: "state-only resources must not drive cleanup automation",
      recommended_action: "review_terraform_state",
      resource_id: "demo-orphaned-artifacts",
      resource_type: "aws_s3_bucket",
      safety_gate: gate("security_review", ["bucket may hold retained artifacts"]),
    }),
    candidate: {
      account_id: MOCK_AWS_ACCOUNT,
      arn: ARTIFACT_BUCKET_ARN,
      cloud_resource_type: "aws_s3_bucket",
      configuration_shape: "none",
      destination_hint: "",
      finding_id: "finding:aws:demo-orphaned-artifacts",
      id: "import-candidate:demo-orphaned-artifacts",
      provider: "aws",
      provider_hint: { source: "hashicorp/aws" },
      refusal_reasons: ["state_only_finding", "security_review_required"],
      region: MOCK_AWS_REGION,
      safety_gate: gate("security_review"),
      status: "refused",
    },
  },
  {
    row: awsRow({
      arn: EDGE_LB_ARN,
      confidence: 0.55,
      environment_candidates: ["demo-prod", "demo-staging"],
      evidence: [atom("atom:demo-edge:ambiguous", "ambiguous_owner", "owner_candidates", "2")],
      finding_kind: "ambiguous_cloud_resource",
      id: "finding:aws:demo-edge",
      management_status: "ambiguous_management",
      outcome: "ambiguous",
      promotion_outcome: "not_promoted",
      promotion_reason: "two environments claim this load balancer",
      recommended_action: "resolve_ownership",
      resource_id: "demo-edge",
      resource_type: "aws_lb",
      safety_gate: gate("review_required"),
      warning_flags: ["multiple_environment_candidates"],
    }),
    candidate: {
      account_id: MOCK_AWS_ACCOUNT,
      arn: EDGE_LB_ARN,
      cloud_resource_type: "aws_lb",
      configuration_shape: "none",
      destination_hint: "",
      finding_id: "finding:aws:demo-edge",
      id: "import-candidate:demo-edge",
      provider: "aws",
      provider_hint: { source: "hashicorp/aws" },
      refusal_reasons: ["ambiguous_finding"],
      region: MOCK_AWS_REGION,
      safety_gate: gate("review_required"),
      status: "refused",
    },
  },
  {
    row: awsRow({
      arn: WORKER_TASK_ARN,
      confidence: 0.9,
      drifted_attributes: [
        {
          attribute: "container_image",
          declared_value: "demo/worker:1.4.0",
          observed_value: "demo/worker:1.5.2",
        },
      ],
      evidence: [
        atom("atom:demo-worker:cloud", "aws_cloud_image", "image", "demo/worker:1.5.2"),
        atom("atom:demo-worker:config", "terraform_config_image", "image", "demo/worker:1.4.0"),
      ],
      finding_kind: "image_version_drift",
      id: "finding:aws:demo-worker",
      management_status: "terraform_managed",
      matched_terraform_state_address: "aws_ecs_task_definition.worker",
      outcome: "exact",
      promotion_outcome: "not_promoted",
      promotion_reason: "value drift is reported, never auto-applied",
      recommended_action: "reconcile_image_version",
      resource_id: "demo-worker:12",
      resource_type: "aws_ecs_task_definition",
      safety_gate: gate("review_required"),
    }),
    candidate: {
      account_id: MOCK_AWS_ACCOUNT,
      arn: WORKER_TASK_ARN,
      cloud_resource_type: "aws_ecs_task_definition",
      configuration_shape: "none",
      destination_hint: "",
      finding_id: "finding:aws:demo-worker",
      id: "import-candidate:demo-worker",
      provider: "aws",
      provider_hint: { source: "hashicorp/aws" },
      refusal_reasons: ["already_managed"],
      region: MOCK_AWS_REGION,
      safety_gate: gate("review_required"),
      status: "refused",
    },
  },
];

function multiRow(fields: Wire): Wire {
  return { generation_id: GENERATION, ...fields };
}

const AWS_SOURCE_STATE: Readonly<Record<string, string>> = {
  ambiguous_cloud_resource: "ambiguous",
  image_version_drift: "value_drift",
  orphaned_cloud_resource: "state_only",
  unmanaged_cloud_resource: "cloud_only",
};

/** Multi-cloud views: the AWS rows as the aggregate reads them, plus GCP and Azure. */
export const MOCK_MULTI_CLOUD_FINDINGS: readonly Wire[] = [
  ...MOCK_AWS_FINDINGS.map(({ row }) =>
    multiRow({
      cloud_resource_uid: row.arn,
      confidence: row.confidence,
      fact_id: `fact:${String(row.id)}`,
      finding_kind: row.finding_kind,
      management_status: row.management_status,
      ...(row.matched_terraform_state_address === undefined
        ? {}
        : { matched_terraform_state_address: row.matched_terraform_state_address }),
      provider: "aws",
      recommended_action: row.recommended_action,
      safety_gate: row.safety_gate,
      scope_id: MOCK_AWS_SCOPE,
      source_state: AWS_SOURCE_STATE[String(row.finding_kind)] ?? "unknown",
      source_system: AWS_SOURCE,
    }),
  ),
  multiRow({
    cloud_resource_uid:
      "//compute.googleapis.com/projects/demo-project/zones/us-central1-a/instances/demo-runner",
    confidence: 0.88,
    fact_id: "fact:gcp:demo-runner",
    finding_kind: "unmanaged_cloud_resource",
    management_status: "cloud_only",
    missing_evidence: ["terraform_state_match"],
    provider: "gcp",
    recommended_action: "import_into_terraform",
    safety_gate: gate("review_required"),
    scope_id: MOCK_GCP_SCOPE,
    source_state: "cloud_only",
    source_system: MULTI_SOURCE,
  }),
  multiRow({
    cloud_resource_uid:
      "/subscriptions/demo-subscription/resourceGroups/demo-rg/providers/Microsoft.Storage/storageAccounts/demologs",
    confidence: 0.74,
    fact_id: "fact:azure:demologs",
    finding_kind: "orphaned_cloud_resource",
    management_status: "terraform_state_only",
    matched_terraform_state_address: "azurerm_storage_account.logs",
    provider: "azure",
    recommended_action: "review_terraform_state",
    safety_gate: gate("review_required"),
    scope_id: MOCK_AZURE_SCOPE,
    source_state: "state_only",
    source_system: MULTI_SOURCE,
  }),
];
