// api/replatformingPosture.ts
// Loaders and normalized contracts for the infrastructure/consultant-oriented
// Replatforming posture and rogue-resource endpoints:
//   - GET /api/v0/replatforming/posture
//   - GET /api/v0/replatforming/rogue-resources

import type { EshuApiClient, EshuApiRequestOptions } from "./client";
import { EshuEnvelopeError, type EshuTruth } from "./envelope";
import { envelopePayload } from "./envelopePayload";

export type TargetCloud = "gcp" | "azure" | "kubernetes";
export type PortabilityTier = "portable" | "managed_equivalent" | "deep_coupling" | "unknown";
export type MigrationEffort = "low" | "medium" | "high" | "unknown";

export interface ReplatformingPostureSummary {
  readonly totalCloudResources: number;
  readonly managedByIac: number;
  readonly managedByTerraform: number;
  readonly managedByKubernetes: number;
  readonly managedByCrossplane: number;
  readonly rogueActionableCount: number;
  readonly rogueEphemeralCount: number;
  readonly iacCoveragePercent: number;
}

export interface ReplatformingIacFootprint {
  readonly terraformStateResources: number;
  readonly terraformDeclaredResources: number;
  readonly terraformModules: number;
  readonly terragruntConfigs: number;
  readonly atlantisProjects: number;
  readonly crossplaneXrds: number;
  readonly kubernetesResources: number;
  readonly argocdApplications: number;
  readonly workloads: number;
}

export interface ReplatformingTierCount {
  readonly iacManaged: number;
  readonly rogue: number;
  readonly total: number;
}

export interface ReplatformingMigrationReadiness {
  readonly targetCloud: TargetCloud;
  readonly portable: ReplatformingTierCount;
  readonly managedEquivalent: ReplatformingTierCount;
  readonly deepCoupling: ReplatformingTierCount;
  readonly codifyFirstBlockers: number;
}

export interface ReplatformingAccountRow {
  readonly provider: string;
  readonly accountId: string;
  readonly accountName?: string;
  readonly total: number;
  readonly managedByIac: number;
  readonly rogueActionable: number;
  readonly rogueEphemeral: number;
  readonly iacCoveragePercent: number;
}

export interface ReplatformingResourceTypeRow {
  readonly provider: string;
  readonly resourceType: string;
  readonly total: number;
  readonly managedByIac: number;
  readonly rogueCount: number;
  readonly ephemeral: boolean;
  readonly portabilityTier: PortabilityTier;
  readonly targetEquivalent: string;
  readonly migrationEffort: MigrationEffort;
  readonly migrationNotes: string;
}

export interface ReplatformingPosture {
  readonly targetCloud: TargetCloud;
  readonly includeEphemeral: boolean;
  readonly summary: ReplatformingPostureSummary;
  readonly iacFootprint: ReplatformingIacFootprint;
  readonly migrationReadiness: ReplatformingMigrationReadiness;
  readonly byAccount: readonly ReplatformingAccountRow[];
  readonly byResourceType: readonly ReplatformingResourceTypeRow[];
  readonly limitations: readonly string[];
  readonly truth: EshuTruth | null;
}

export interface RogueCloudResourceRow {
  readonly uid: string;
  readonly name: string;
  readonly resourceId: string;
  readonly resourceType: string;
  readonly provider: string;
  readonly accountId: string;
  readonly accountName?: string;
  readonly region: string;
  readonly arn: string;
  readonly ephemeral: boolean;
  readonly portabilityTier: PortabilityTier;
  readonly targetEquivalent: string;
  readonly migrationEffort: MigrationEffort;
  readonly migrationNotes: string;
}

export interface RogueResourcesPage {
  readonly targetCloud: TargetCloud;
  readonly includeEphemeral: boolean;
  readonly totalCount: number;
  readonly limit: number;
  readonly offset: number;
  readonly nextOffset: number | null;
  readonly truncated: boolean;
  readonly resources: readonly RogueCloudResourceRow[];
  readonly limitations: readonly string[];
  readonly truth: EshuTruth | null;
}

export interface ReplatformingPostureQuery {
  readonly targetCloud?: TargetCloud;
  readonly provider?: string;
  readonly accountId?: string;
  readonly includeEphemeral?: boolean;
}

export interface RogueResourcesQuery extends ReplatformingPostureQuery {
  readonly resourceType?: string;
  readonly q?: string;
  readonly limit?: number;
  readonly offset?: number;
}

export const REPLATFORMING_POSTURE_PATHS = {
  posture: "/api/v0/replatforming/posture",
  rogueResources: "/api/v0/replatforming/rogue-resources",
} as const;

export const TARGET_CLOUDS: readonly {
  readonly id: TargetCloud;
  readonly label: string;
  readonly subtitle: string;
}[] = [
  { id: "gcp", label: "Google Cloud (GCP)", subtitle: "GKE, Cloud SQL, GCS, Pub/Sub, Cloud Run" },
  {
    id: "azure",
    label: "Microsoft Azure",
    subtitle: "AKS, Azure SQL, Blob, Service Bus, Container Apps",
  },
  {
    id: "kubernetes",
    label: "Kubernetes / Cloud-Agnostic",
    subtitle: "CNCF K8s, Crossplane, ArgoCD, portable operators",
  },
];

type Wire = Record<string, unknown>;

export async function loadReplatformingPosture(
  client: EshuApiClient,
  query: ReplatformingPostureQuery = {},
  options: EshuApiRequestOptions = {},
): Promise<ReplatformingPosture> {
  const params = new URLSearchParams();
  params.set("target_cloud", query.targetCloud ?? "gcp");
  if (query.provider?.trim()) params.set("provider", query.provider.trim());
  if (query.accountId?.trim()) params.set("account_id", query.accountId.trim());
  if (query.includeEphemeral) params.set("include_ephemeral", "true");

  const response = await client.get<Wire>(
    `${REPLATFORMING_POSTURE_PATHS.posture}?${params.toString()}`,
    options,
  );
  if (response.error !== null) throw new EshuEnvelopeError(response.error);
  const unwrapped = envelopePayload<Wire>(response);
  if (unwrapped === null) throw new Error("replatforming posture returned no data");
  const raw = unwrapped.data;

  const summary = asRecord(raw.summary);
  const footprint = asRecord(raw.iac_footprint);
  const readiness = asRecord(raw.migration_readiness);
  const targetCloud = asTargetCloud(raw.target_cloud, query.targetCloud ?? "gcp");

  return {
    targetCloud,
    includeEphemeral: raw.include_ephemeral === true,
    summary: {
      totalCloudResources: asInt(summary.total_cloud_resources),
      managedByIac: asInt(summary.managed_by_iac),
      managedByTerraform: asInt(summary.managed_by_terraform),
      managedByKubernetes: asInt(summary.managed_by_kubernetes),
      managedByCrossplane: asInt(summary.managed_by_crossplane),
      rogueActionableCount: asInt(summary.rogue_actionable_count),
      rogueEphemeralCount: asInt(summary.rogue_ephemeral_count),
      iacCoveragePercent: asNumber(summary.iac_coverage_percent),
    },
    iacFootprint: {
      terraformStateResources: asInt(footprint.terraform_state_resources),
      terraformDeclaredResources: asInt(footprint.terraform_declared_resources),
      terraformModules: asInt(footprint.terraform_modules),
      terragruntConfigs: asInt(footprint.terragrunt_configs),
      atlantisProjects: asInt(footprint.atlantis_projects),
      crossplaneXrds: asInt(footprint.crossplane_xrds),
      kubernetesResources: asInt(footprint.kubernetes_resources),
      argocdApplications: asInt(footprint.argocd_applications),
      workloads: asInt(footprint.workloads),
    },
    migrationReadiness: {
      targetCloud: asTargetCloud(readiness.target_cloud, targetCloud),
      portable: normalizeTier(readiness.portable),
      managedEquivalent: normalizeTier(readiness.managed_equivalent),
      deepCoupling: normalizeTier(readiness.deep_coupling),
      codifyFirstBlockers: asInt(readiness.codify_first_blockers),
    },
    byAccount: asRows(raw.by_account).map((row) => ({
      provider: asStr(row.provider) || "unknown",
      accountId: asStr(row.account_id),
      accountName: asStr(row.account_name) || undefined,
      total: asInt(row.total),
      managedByIac: asInt(row.managed_by_iac),
      rogueActionable: asInt(row.rogue_actionable),
      rogueEphemeral: asInt(row.rogue_ephemeral),
      iacCoveragePercent: asNumber(row.iac_coverage_percent),
    })),
    byResourceType: asRows(raw.by_resource_type).map((row) => ({
      provider: asStr(row.provider) || "unknown",
      resourceType: asStr(row.resource_type) || "unknown",
      total: asInt(row.total),
      managedByIac: asInt(row.managed_by_iac),
      rogueCount: asInt(row.rogue_count),
      ephemeral: row.ephemeral === true,
      portabilityTier: asPortabilityTier(row.portability_tier),
      targetEquivalent: asStr(row.target_equivalent),
      migrationEffort: asEffort(row.migration_effort),
      migrationNotes: asStr(row.migration_notes),
    })),
    limitations: asStrings(raw.limitations),
    truth: response.truth,
  };
}

export async function loadRogueCloudResources(
  client: EshuApiClient,
  query: RogueResourcesQuery = {},
  options: EshuApiRequestOptions = {},
): Promise<RogueResourcesPage> {
  const params = new URLSearchParams();
  params.set("target_cloud", query.targetCloud ?? "gcp");
  if (query.provider?.trim()) params.set("provider", query.provider.trim());
  if (query.accountId?.trim()) params.set("account_id", query.accountId.trim());
  if (query.resourceType?.trim()) params.set("resource_type", query.resourceType.trim());
  if (query.q?.trim()) params.set("q", query.q.trim());
  if (query.includeEphemeral) params.set("include_ephemeral", "true");
  params.set("limit", String(query.limit ?? 50));
  if (query.offset && query.offset > 0) params.set("offset", String(query.offset));

  const response = await client.get<Wire>(
    `${REPLATFORMING_POSTURE_PATHS.rogueResources}?${params.toString()}`,
    options,
  );
  if (response.error !== null) throw new EshuEnvelopeError(response.error);
  const unwrapped = envelopePayload<Wire>(response);
  if (unwrapped === null) throw new Error("rogue cloud resources returned no data");
  const raw = unwrapped.data;

  const nextRaw = raw.next_offset;
  const nextOffset =
    typeof nextRaw === "number" && Number.isFinite(nextRaw) ? Math.trunc(nextRaw) : null;

  return {
    targetCloud: asTargetCloud(raw.target_cloud, query.targetCloud ?? "gcp"),
    includeEphemeral: raw.include_ephemeral === true,
    totalCount: asInt(raw.total_count),
    limit: asInt(raw.limit) || (query.limit ?? 50),
    offset: asInt(raw.offset),
    nextOffset,
    truncated: raw.truncated === true,
    resources: asRows(raw.resources).map((row) => ({
      uid: asStr(row.uid),
      name: asStr(row.name),
      resourceId: asStr(row.resource_id),
      resourceType: asStr(row.resource_type),
      provider: asStr(row.provider) || "unknown",
      accountId: asStr(row.account_id),
      accountName: asStr(row.account_name) || undefined,
      region: asStr(row.region),
      arn: asStr(row.arn),
      ephemeral: row.ephemeral === true,
      portabilityTier: asPortabilityTier(row.portability_tier),
      targetEquivalent: asStr(row.target_equivalent),
      migrationEffort: asEffort(row.migration_effort),
      migrationNotes: asStr(row.migration_notes),
    })),
    limitations: asStrings(raw.limitations),
    truth: response.truth,
  };
}

function asRecord(v: unknown): Wire {
  return v !== null && typeof v === "object" && !Array.isArray(v) ? (v as Wire) : {};
}

function asRows(v: unknown): readonly Wire[] {
  return Array.isArray(v) ? v.map(asRecord) : [];
}

function asStr(v: unknown): string {
  return typeof v === "string" ? v.trim() : "";
}

function asInt(v: unknown): number {
  return typeof v === "number" && Number.isFinite(v) ? Math.trunc(v) : 0;
}

function asNumber(v: unknown): number {
  return typeof v === "number" && Number.isFinite(v) ? v : 0;
}

function asStrings(v: unknown): readonly string[] {
  return Array.isArray(v)
    ? v.filter((x): x is string => typeof x === "string" && x.trim().length > 0)
    : [];
}

function asTargetCloud(v: unknown, fallback: TargetCloud = "gcp"): TargetCloud {
  const s = asStr(v).toLowerCase();
  if (s === "gcp" || s === "azure" || s === "kubernetes") return s;
  return fallback;
}

function asPortabilityTier(v: unknown): PortabilityTier {
  const s = asStr(v).toLowerCase();
  if (s === "portable" || s === "managed_equivalent" || s === "deep_coupling") return s;
  return "unknown";
}

function asEffort(v: unknown): MigrationEffort {
  const s = asStr(v).toLowerCase();
  if (s === "low" || s === "medium" || s === "high") return s;
  return "unknown";
}

function normalizeTier(v: unknown): ReplatformingTierCount {
  const rec = asRecord(v);
  return {
    iacManaged: asInt(rec.iac_managed),
    rogue: asInt(rec.rogue),
    total: asInt(rec.total),
  };
}
