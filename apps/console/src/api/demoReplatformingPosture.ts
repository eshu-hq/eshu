// api/demoReplatformingPosture.ts
// Wire-faithful synthetic demo/E2E responses for:
//   - GET /api/v0/replatforming/posture
//   - GET /api/v0/replatforming/rogue-resources

import type { ReplatformingWireOutcome } from "./demoReplatformingFixtures";

const DEMO_ACCOUNTS = [
  {
    provider: "aws",
    account_id: "111111111111",
    account_name: "demo-prod",
    total: 420,
    managed_by_iac: 240,
    rogue_actionable: 120,
    rogue_ephemeral: 60,
    iac_coverage_percent: 57.1,
  },
  {
    provider: "aws",
    account_id: "222222222222",
    account_name: "demo-stage",
    total: 180,
    managed_by_iac: 110,
    rogue_actionable: 45,
    rogue_ephemeral: 25,
    iac_coverage_percent: 61.1,
  },
  {
    provider: "cloudflare",
    account_id: "cf-demo-0001",
    account_name: "demo-edge",
    total: 42,
    managed_by_iac: 12,
    rogue_actionable: 30,
    rogue_ephemeral: 0,
    iac_coverage_percent: 28.6,
  },
] as const;

interface DemoResourceType {
  readonly provider: string;
  readonly resource_type: string;
  readonly total: number;
  readonly managed_by_iac: number;
  readonly rogue_count: number;
  readonly ephemeral: boolean;
  readonly portability_tier: "portable" | "managed_equivalent" | "deep_coupling";
  readonly migration_effort: "low" | "medium" | "high";
  readonly target_by_cloud: Readonly<Record<string, string>>;
  readonly notes: string;
}

const DEMO_TYPES: readonly DemoResourceType[] = [
  {
    provider: "aws",
    resource_type: "aws_s3_bucket",
    total: 68,
    managed_by_iac: 38,
    rogue_count: 30,
    ephemeral: false,
    portability_tier: "managed_equivalent",
    migration_effort: "medium",
    target_by_cloud: {
      gcp: "Cloud Storage (GCS)",
      azure: "Azure Blob Storage",
      kubernetes: "S3-compatible Object Store (Ceph/MinIO)",
    },
    notes:
      "Swap Terraform provider resources, transfer bucket objects, and migrate presigned URL/IAM callers.",
  },
  {
    provider: "aws",
    resource_type: "aws_ec2_instance",
    total: 94,
    managed_by_iac: 44,
    rogue_count: 50,
    ephemeral: false,
    portability_tier: "managed_equivalent",
    migration_effort: "medium",
    target_by_cloud: {
      gcp: "Compute Engine VM",
      azure: "Azure Virtual Machine",
      kubernetes: "Containerize into Kubernetes Deployment",
    },
    notes:
      "Adopt unmanaged instances into IaC or containerize workloads onto Kubernetes before cutover.",
  },
  {
    provider: "aws",
    resource_type: "aws_iam_role",
    total: 140,
    managed_by_iac: 80,
    rogue_count: 60,
    ephemeral: false,
    portability_tier: "deep_coupling",
    migration_effort: "high",
    target_by_cloud: {
      gcp: "GCP IAM Service Account & Workload Identity",
      azure: "Microsoft Entra Managed Identity",
      kubernetes: "Kubernetes RBAC & OIDC ServiceAccount",
    },
    notes:
      "Redesign trust policies, least-privilege role bindings, and service identity federation.",
  },
  {
    provider: "aws",
    resource_type: "aws_ecr_repository",
    total: 48,
    managed_by_iac: 36,
    rogue_count: 12,
    ephemeral: false,
    portability_tier: "portable",
    migration_effort: "low",
    target_by_cloud: {
      gcp: "Artifact Registry",
      azure: "Azure Container Registry",
      kubernetes: "OCI Registry (Harbor / GHCR)",
    },
    notes: "OCI-standard images mirror directly with CI registry credential swap.",
  },
  {
    provider: "cloudflare",
    resource_type: "cloudflare_dns_record",
    total: 42,
    managed_by_iac: 12,
    rogue_count: 30,
    ephemeral: false,
    portability_tier: "portable",
    migration_effort: "low",
    target_by_cloud: {
      gcp: "Keep Cloudflare (Cloud-Agnostic) or Cloud DNS",
      azure: "Keep Cloudflare (Cloud-Agnostic) or Azure DNS",
      kubernetes: "Keep Cloudflare + external-dns",
    },
    notes: "Cloudflare DNS is already cloud-agnostic; import rogue records into Terraform.",
  },
  {
    provider: "aws",
    resource_type: "aws_ec2_network_interface",
    total: 85,
    managed_by_iac: 0,
    rogue_count: 85,
    ephemeral: true,
    portability_tier: "managed_equivalent",
    migration_effort: "low",
    target_by_cloud: {
      gcp: "VPC Network Interface (auto-provisioned)",
      azure: "Azure NIC (auto-provisioned)",
      kubernetes: "CNI Pod Interface",
    },
    notes: "Ephemeral interface recreated automatically when parent compute/LB moves.",
  },
];

const DEMO_ROGUE_RESOURCES = [
  {
    uid: "cloud_resource:demo-s3-unmanaged-01",
    name: "demo-prod-legacy-exports",
    resource_id: "demo-prod-legacy-exports",
    resource_type: "aws_s3_bucket",
    provider: "aws",
    account_id: "111111111111",
    account_name: "demo-prod",
    region: "us-east-1",
    arn: "arn:aws:s3:::demo-prod-legacy-exports",
    ephemeral: false,
    portability_tier: "managed_equivalent",
    migration_effort: "medium",
  },
  {
    uid: "cloud_resource:demo-ec2-unmanaged-01",
    name: "legacy-bastion-01",
    resource_id: "i-0abc1234567890def",
    resource_type: "aws_ec2_instance",
    provider: "aws",
    account_id: "111111111111",
    account_name: "demo-prod",
    region: "us-east-1",
    arn: "arn:aws:ec2:us-east-1:111111111111:instance/i-0abc1234567890def",
    ephemeral: false,
    portability_tier: "managed_equivalent",
    migration_effort: "medium",
  },
  {
    uid: "cloud_resource:demo-iam-unmanaged-01",
    name: "ad-hoc-analytics-role",
    resource_id: "ad-hoc-analytics-role",
    resource_type: "aws_iam_role",
    provider: "aws",
    account_id: "222222222222",
    account_name: "demo-stage",
    region: "global",
    arn: "arn:aws:iam::222222222222:role/ad-hoc-analytics-role",
    ephemeral: false,
    portability_tier: "deep_coupling",
    migration_effort: "high",
  },
  {
    uid: "cloud_resource:demo-cf-unmanaged-01",
    name: "legacy.example.test",
    resource_id: "cf-rec-001",
    resource_type: "cloudflare_dns_record",
    provider: "cloudflare",
    account_id: "cf-demo-0001",
    account_name: "demo-edge",
    region: "global",
    arn: "",
    ephemeral: false,
    portability_tier: "portable",
    migration_effort: "low",
  },
] as const;

export function demoReplatformingPostureResponse(
  params: URLSearchParams,
): ReplatformingWireOutcome {
  const targetCloud = (params.get("target_cloud") ?? "gcp").trim().toLowerCase();
  const provider = (params.get("provider") ?? "").trim().toLowerCase();
  const accountId = (params.get("account_id") ?? "").trim();
  const includeEphemeral = params.get("include_ephemeral") === "true";

  const accounts = DEMO_ACCOUNTS.filter(
    (a) => (!provider || a.provider === provider) && (!accountId || a.account_id === accountId),
  );
  const types = DEMO_TYPES.filter((t) => !provider || t.provider === provider).map((t) => ({
    provider: t.provider,
    resource_type: t.resource_type,
    total: t.total,
    managed_by_iac: t.managed_by_iac,
    rogue_count: t.rogue_count,
    ephemeral: t.ephemeral,
    portability_tier: t.portability_tier,
    target_equivalent: t.target_by_cloud[targetCloud] ?? t.target_by_cloud.gcp,
    migration_effort: t.migration_effort,
    migration_notes: t.notes,
  }));

  const totalCloud = accounts.reduce((acc, a) => acc + a.total, 0);
  const managed = accounts.reduce((acc, a) => acc + a.managed_by_iac, 0);
  const rogueAct = accounts.reduce((acc, a) => acc + a.rogue_actionable, 0);
  const rogueEph = accounts.reduce((acc, a) => acc + a.rogue_ephemeral, 0);

  return {
    capability: "replatforming.posture",
    ok: true,
    data: {
      analysis_status: "replatforming_posture",
      target_cloud: targetCloud,
      include_ephemeral: includeEphemeral,
      summary: {
        total_cloud_resources: totalCloud,
        managed_by_iac: managed,
        managed_by_terraform: Math.max(0, managed - 12),
        managed_by_kubernetes: 10,
        managed_by_crossplane: 2,
        rogue_actionable_count: rogueAct,
        rogue_ephemeral_count: rogueEph,
        iac_coverage_percent:
          totalCloud > 0 ? Number(((managed / totalCloud) * 100).toFixed(1)) : 0,
      },
      iac_footprint: {
        terraform_state_resources: 350,
        terraform_declared_resources: 390,
        terraform_modules: 42,
        terragrunt_configs: 18,
        atlantis_projects: 14,
        crossplane_xrds: 4,
        kubernetes_resources: 120,
        argocd_applications: 8,
        workloads: 16,
      },
      migration_readiness: {
        target_cloud: targetCloud,
        portable: { iac_managed: 48, rogue: 42, total: 90 },
        managed_equivalent: { iac_managed: 82, rogue: 80, total: 162 },
        deep_coupling: { iac_managed: 80, rogue: 60, total: 140 },
        codify_first_blockers: rogueAct,
      },
      by_account: accounts,
      by_resource_type: types,
      limitations: [
        "Demo mode fixture representing Terraform, Crossplane, Kubernetes, and unmanaged cloud coverage.",
      ],
    },
  };
}

export function demoReplatformingRogueResponse(params: URLSearchParams): ReplatformingWireOutcome {
  const targetCloud = (params.get("target_cloud") ?? "gcp").trim().toLowerCase();
  const provider = (params.get("provider") ?? "").trim().toLowerCase();
  const accountId = (params.get("account_id") ?? "").trim();
  const resourceType = (params.get("resource_type") ?? "").trim();
  const q = (params.get("q") ?? "").trim().toLowerCase();
  const includeEphemeral = params.get("include_ephemeral") === "true";

  const filtered = DEMO_ROGUE_RESOURCES.filter((r) => {
    if (!includeEphemeral && r.ephemeral) return false;
    if (provider && r.provider !== provider) return false;
    if (accountId && r.account_id !== accountId) return false;
    if (resourceType && r.resource_type !== resourceType) return false;
    if (q) {
      const hay =
        `${r.name} ${r.resource_id} ${r.resource_type} ${r.account_id} ${r.account_name} ${r.arn}`.toLowerCase();
      if (!hay.includes(q)) return false;
    }
    return true;
  }).map((r) => {
    const typeMeta = DEMO_TYPES.find((t) => t.resource_type === r.resource_type);
    return {
      ...r,
      target_equivalent:
        typeMeta?.target_by_cloud[targetCloud] ??
        typeMeta?.target_by_cloud.gcp ??
        "Target equivalent",
      migration_notes: typeMeta?.notes ?? "",
    };
  });

  const rawLimit = Number(params.get("limit") ?? "50");
  const limit =
    Number.isFinite(rawLimit) && rawLimit > 0 ? Math.min(200, Math.trunc(rawLimit)) : 50;
  const rawOffset = Number(params.get("offset") ?? "0");
  const offset = Number.isFinite(rawOffset) && rawOffset >= 0 ? Math.trunc(rawOffset) : 0;
  const pageRows = filtered.slice(offset, offset + limit);
  const nextOffset = offset + pageRows.length < filtered.length ? offset + pageRows.length : null;

  return {
    capability: "replatforming.rogue_resources",
    ok: true,
    data: {
      analysis_status: "replatforming_rogue_resources",
      target_cloud: targetCloud,
      include_ephemeral: includeEphemeral,
      total_count: filtered.length,
      limit,
      offset,
      next_offset: nextOffset,
      truncated: nextOffset !== null,
      resources: pageRows,
      limitations: [],
    },
  };
}
