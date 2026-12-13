import type { CICDRunCorrelationInventoryGroup } from "../../api/cicdRunCorrelations";
import { demoDefaults } from "../../api/demoClient";

const INVENTORY_GROUPS: readonly CICDRunCorrelationInventoryGroup[] = [
  "outcome",
  "environment",
  "repository_id",
  "provider",
];

export type CicdTab = "correlations" | "runs" | "deployments";

export const CICD_TABS: readonly { readonly id: CicdTab; readonly label: string }[] = [
  { id: "correlations", label: "Correlations" },
  { id: "runs", label: "Workflow runs" },
  { id: "deployments", label: "Deployments" },
];

export interface CicdCorrelationFormState {
  readonly artifactDigest: string;
  readonly commitSha: string;
  readonly environment: string;
  readonly imageRef: string;
  readonly inventoryGroup: CICDRunCorrelationInventoryGroup;
  readonly limit: string;
  readonly outcome: string;
  readonly provider: string;
  readonly providerRunId: string;
  readonly repositoryId: string;
  readonly scopeId: string;
}

export interface SharedCicdFilters {
  readonly commitSha: string;
  readonly environment: string;
  readonly provider: string;
  readonly repositoryId: string;
  readonly scopeId: string;
}

export const EMPTY_CORRELATION_FORM: CicdCorrelationFormState = {
  artifactDigest: "",
  commitSha: "",
  environment: "",
  imageRef: "",
  inventoryGroup: "outcome",
  limit: "25",
  outcome: "",
  provider: "",
  providerRunId: "",
  repositoryId: "",
  scopeId: "",
};

export function activeCicdTab(params: URLSearchParams): CicdTab {
  const raw = params.get("tab")?.trim().toLowerCase();
  if (raw === "runs") return "runs";
  if (raw === "deployments") return "deployments";
  return "correlations";
}

export function normalizeInventoryGroup(raw: string | null): CICDRunCorrelationInventoryGroup {
  const trimmed = raw?.trim() ?? "";
  for (const group of INVENTORY_GROUPS) {
    if (group === trimmed) return group;
  }
  return "outcome";
}

export function correlationFiltersFromSearch(
  searchParams: URLSearchParams,
  demoMode = false,
  demoCleared = false,
): CicdCorrelationFormState {
  const useDemoDefaults = demoMode && !demoCleared;
  return {
    artifactDigest: searchParams.get("artifact_digest") ?? "",
    commitSha: searchParams.get("commit_sha") ?? "",
    environment:
      searchParams.get("environment") ?? (useDemoDefaults ? demoDefaults.cicd.environment : ""),
    imageRef: searchParams.get("image_ref") ?? "",
    inventoryGroup: normalizeInventoryGroup(searchParams.get("group_by")),
    limit: searchParams.get("limit") ?? "25",
    outcome: searchParams.get("outcome") ?? "",
    provider: searchParams.get("provider") ?? "",
    providerRunId: searchParams.get("provider_run_id") ?? searchParams.get("run_id") ?? "",
    repositoryId:
      searchParams.get("repository_id") ?? (useDemoDefaults ? demoDefaults.cicd.repositoryId : ""),
    scopeId: searchParams.get("scope_id") ?? "",
  };
}

export function correlationSearchParams(
  tab: CicdTab,
  form: CicdCorrelationFormState,
): URLSearchParams {
  const params = new URLSearchParams();
  if (tab !== "correlations") {
    params.set("tab", tab);
  }
  addParam(params, "scope_id", form.scopeId);
  addParam(params, "repository_id", form.repositoryId);
  addParam(params, "commit_sha", form.commitSha);
  addParam(params, "provider", form.provider);
  addParam(params, "provider_run_id", form.providerRunId);
  addParam(params, "artifact_digest", form.artifactDigest);
  addParam(params, "image_ref", form.imageRef);
  addParam(params, "environment", form.environment);
  addParam(params, "outcome", form.outcome);
  if (form.inventoryGroup !== "outcome") {
    params.set("group_by", form.inventoryGroup);
  }
  const trimmedLimit = form.limit.trim();
  if (trimmedLimit.length > 0 && trimmedLimit !== "25") {
    params.set("limit", trimmedLimit);
  }
  return params;
}

export function correlationScopeKey(form: CicdCorrelationFormState): string {
  return JSON.stringify([
    form.scopeId.trim(),
    form.repositoryId.trim(),
    form.commitSha.trim(),
    form.provider.trim(),
    form.providerRunId.trim(),
    form.artifactDigest.trim(),
    form.imageRef.trim(),
    form.environment.trim(),
    form.outcome.trim(),
    form.limit.trim() || "25",
    form.inventoryGroup,
  ]);
}

export function sharedFiltersFromCorrelation(form: CicdCorrelationFormState): SharedCicdFilters {
  return {
    commitSha: form.commitSha.trim(),
    environment: form.environment.trim(),
    provider: form.provider.trim(),
    repositoryId: form.repositoryId.trim(),
    scopeId: form.scopeId.trim(),
  };
}

export function sharedFiltersKey(filters: SharedCicdFilters): string {
  return JSON.stringify([
    filters.scopeId,
    filters.repositoryId,
    filters.commitSha,
    filters.environment,
    filters.provider,
  ]);
}

export function parseLimitInput(raw: string, fallback = 25): number {
  const trimmed = raw.trim();
  if (trimmed.length === 0) return fallback;
  const parsed = Number(trimmed);
  return Number.isFinite(parsed) ? parsed : fallback;
}

export function safeExternalHref(raw: string): string | null {
  const trimmed = raw.trim();
  if (!/^https?:\/\//i.test(trimmed)) return null;
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol !== "http:" && parsed.protocol !== "https:") return null;
    return parsed.toString();
  } catch {
    return null;
  }
}

function addParam(params: URLSearchParams, key: string, value: string): void {
  const trimmed = value.trim();
  if (trimmed.length > 0) params.set(key, trimmed);
}
