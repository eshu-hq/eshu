// test/replatformingFixtures.ts
// Wire-shaped Go replatforming payloads shared by the adapter and workbench
// tests (#12820). Synthetic AWS account ids only (documentation-style
// 123456789012 / 210987654321); every key mirrors go/internal/query/iac.

export function replatformingTruth(capability: string): Record<string, unknown> {
  return {
    basis: "semantic_facts",
    capability,
    freshness: { state: "fresh" },
    level: "derived",
    profile: "local_authoritative",
  };
}

export function replatformingSelectorWire(
  overrides: Readonly<Record<string, unknown>> = {},
): Record<string, unknown> {
  return {
    count: 3,
    empty_scope_count: 1,
    finding_kinds: [
      "ambiguous_cloud_resource",
      "orphaned_cloud_resource",
      "unmanaged_cloud_resource",
      "unknown_cloud_resource",
    ],
    limit: 200,
    offset: 0,
    page_sizes: [25, 50, 100, 200],
    readiness: {
      detail: "3 active AWS collector scope(s) are available.",
      next_action: "Choose an account, region, or source scope to review a bounded plan.",
      state: "ready",
    },
    scopes: [
      {
        account_id: "123456789012",
        finding_count: 3,
        label: "lambda in us-east-1 (account ...9012)",
        region: "us-east-1",
        scope_id: "aws:123456789012:us-east-1:lambda",
        service: "lambda",
      },
      {
        account_id: "123456789012",
        finding_count: 0,
        label: "s3 in us-west-2 (account ...9012)",
        region: "us-west-2",
        scope_id: "aws:123456789012:us-west-2:s3",
        service: "s3",
      },
      {
        account_id: "210987654321",
        finding_count: 2,
        label: "ec2 in us-east-2 (account ...4321)",
        region: "us-east-2",
        scope_id: "aws:210987654321:us-east-2:ec2",
        service: "ec2",
      },
    ],
    supported_scope_kinds: ["account", "region", "service"],
    truncated: false,
    ...overrides,
  };
}

export function replatformingRollupsWire(
  overrides: Readonly<Record<string, unknown>> = {},
): Record<string, unknown> {
  return {
    account_id: "123456789012",
    dimensions: {
      account: [
        {
          key: "123456789012",
          readiness: { import_ready: 1, needs_review: 2, refused: 1 },
          source_state_counts: { derived: 3, rejected: 1 },
          total: 4,
        },
      ],
      environment: [
        {
          key: "prod",
          readiness: { import_ready: 1, needs_review: 1, refused: 1 },
          source_state_counts: { derived: 2, rejected: 1 },
          total: 3,
        },
      ],
      service: [
        {
          key: "payments-api",
          readiness: { import_ready: 1, needs_review: 0, refused: 1 },
          source_state_counts: { derived: 1, rejected: 1 },
          total: 2,
        },
      ],
    },
    limit: 100,
    next_offset: null,
    offset: 0,
    readiness_totals: { import_ready: 1, needs_review: 2, refused: 1 },
    rollup_findings_count: 4,
    source_state_totals: { derived: 3, rejected: 1 },
    story: "4 active AWS replatforming findings matched 123456789012.",
    total_findings_count: 4,
    truncated: false,
    ...overrides,
  };
}

export function replatformingPlanWire(
  overrides: Readonly<Record<string, unknown>> = {},
): Record<string, unknown> {
  return {
    blast_radius_summaries: [{ group_id: "low", item_count: 1, severity: "low" }],
    items_count: 2,
    limit: 100,
    next_offset: null,
    offset: 0,
    plan: {
      contract_version: "v1",
      items: [
        {
          blast_radius_group: "low",
          confidence: "derived",
          finding_kind: "orphaned_cloud_resource",
          import_candidate: { resource_type: "aws_lambda_function", status: "ready" },
          item_id: "fact:ready-lambda",
          management_status: "cloud_only",
          owner_candidates: [{ confidence: "derived", kind: "service", value: "payments-api" }],
          provider: "aws",
          resource_type: "lambda",
          safety_gate: { outcome: "allowed", review_required: false },
          source_state: "derived",
          stable_id: "arn:aws:lambda:us-east-1:123456789012:function:payments-api",
          wave_id: "wave-1-early-safe",
        },
        {
          blast_radius_group: "blocked",
          import_candidate: { refusal_reasons: ["security_review_required"], status: "refused" },
          item_id: "fact:blocked-role",
          management_status: "cloud_only",
          provider: "aws",
          resource_type: "iam",
          safety_gate: { outcome: "security_review_required", review_required: true },
          source_state: "rejected",
          stable_id: "arn:aws:iam::123456789012:role/app",
          wave_id: "wave-3-blocked",
        },
      ],
      non_goals: [
        "does not run Terraform or any migration",
        "does not import resources or mutate cloud state",
        "does not write user repositories",
        "does not promote provider observations to ownership truth without reducer-owned evidence",
      ],
      scope: { account: "123456789012", kind: "account" },
      waves: [
        {
          id: "wave-1-early-safe",
          item_ids: ["fact:ready-lambda"],
          order: 1,
          rationale: "ready candidates first",
        },
      ],
    },
    ready_import_count: 1,
    refused_import_count: 1,
    scope_kind: "account",
    story: "Replatforming plan for account scope inspected 2 active IaC management findings.",
    total_findings_count: 2,
    truncated: false,
    wave_summaries: [{ item_count: 1, order: 1, wave_id: "wave-1-early-safe" }],
    ...overrides,
  };
}

export function replatformingOwnershipWire(
  overrides: Readonly<Record<string, unknown>> = {},
): Record<string, unknown> {
  return {
    ambiguous_count: 1,
    limit: 100,
    next_offset: null,
    offset: 0,
    ownership_packets: [
      {
        freshness: { state: "fresh" },
        item_id: "fact:ready-lambda",
        missing_evidence: ["terraform_state_address"],
        owner_candidates: [{ confidence: "derived", kind: "service", value: "payments-api" }],
        provider: "aws",
        safety_gate: { outcome: "allowed", review_required: false },
        source_state: "derived",
        stable_id: "arn:aws:lambda:us-east-1:123456789012:function:payments-api",
      },
    ],
    packets_count: 1,
    rejected_count: 0,
    story: "1 active AWS drift findings matched 123456789012; composed 1 ownership packets.",
    total_findings_count: 1,
    truncated: false,
    unattributed_count: 0,
    ...overrides,
  };
}

/**
 * Go offset paging over `total` synthetic findings: returned = min(limit,
 * total - offset), truncated = offset+returned < total, next_offset =
 * offset+returned or null (ManagementTruncated / ManagementNextOffset).
 */
export function replatformingWindow(
  body: Readonly<Record<string, unknown>>,
  total: number,
): {
  readonly limit: number;
  readonly next_offset: number | null;
  readonly offset: number;
  readonly returned: number;
  readonly total_findings_count: number;
  readonly truncated: boolean;
} {
  const limit = typeof body.limit === "number" && body.limit > 0 ? Math.min(body.limit, 500) : 100;
  const offset = typeof body.offset === "number" && body.offset > 0 ? body.offset : 0;
  const returned = Math.max(0, Math.min(limit, total - offset));
  const truncated = offset + returned < total;
  return {
    limit,
    next_offset: truncated ? offset + returned : null,
    offset,
    returned,
    total_findings_count: total,
    truncated,
  };
}
