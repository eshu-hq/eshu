import type { CloudDriftProvider, CloudDriftQuery } from "../api/cloudDrift";

const PAGE_LIMIT = 50;

export interface DriftFilters {
  readonly accountId: string;
  readonly projectId: string;
  readonly provider: CloudDriftProvider;
  readonly region: string;
  readonly scopeId: string;
  readonly subscriptionId: string;
}

export const EMPTY_FILTERS: DriftFilters = {
  accountId: "",
  projectId: "",
  provider: "",
  region: "",
  scopeId: "",
  subscriptionId: "",
};

/** URL search keys owned by the runtime tab, in the order they are written. */
export const RUNTIME_SEARCH_KEYS = [
  ["provider", "provider"],
  ["account_id", "accountId"],
  ["project_id", "projectId"],
  ["subscription_id", "subscriptionId"],
  ["region", "region"],
  ["scope_id", "scopeId"],
] as const satisfies readonly (readonly [string, keyof DriftFilters])[];

/**
 * Reads the applied runtime filters from the URL. defaults (demo mode only)
 * fills each field the URL leaves unset; callers drop defaults once the user
 * has submitted or reset, so Reset stays empty in demo mode.
 */
export function filtersFromSearch(
  params: URLSearchParams,
  defaults: Partial<DriftFilters> | undefined,
): DriftFilters {
  const provider = params.get("provider") ?? "";
  return {
    accountId: params.get("account_id") ?? defaults?.accountId ?? "",
    projectId: params.get("project_id") ?? defaults?.projectId ?? "",
    provider:
      provider === "aws" || provider === "gcp" || provider === "azure"
        ? provider
        : (defaults?.provider ?? ""),
    region: params.get("region") ?? defaults?.region ?? "",
    scopeId: params.get("scope_id") ?? defaults?.scopeId ?? "",
    subscriptionId: params.get("subscription_id") ?? defaults?.subscriptionId ?? "",
  };
}

/** Returns params with the runtime filters replaced; other keys are kept. */
export function searchWithFilters(params: URLSearchParams, filters: DriftFilters): URLSearchParams {
  const next = new URLSearchParams(params);
  for (const [key, field] of RUNTIME_SEARCH_KEYS) {
    const value = filters[field].trim();
    if (value === "") next.delete(key);
    else next.set(key, value);
  }
  return next;
}

/** Stable identity of an applied filter set; equal filters give equal keys. */
export function filtersKey(filters: DriftFilters): string {
  return RUNTIME_SEARCH_KEYS.map(([key, field]) => `${key}=${filters[field].trim()}`).join("&");
}

export function queryFor(filters: DriftFilters, offset: number): CloudDriftQuery {
  return {
    accountId: cleanFilter(filters.accountId),
    limit: PAGE_LIMIT,
    offset,
    projectId: cleanFilter(filters.projectId),
    provider: filters.provider,
    region: cleanFilter(filters.region),
    scopeId: cleanFilter(filters.scopeId),
    subscriptionId: cleanFilter(filters.subscriptionId),
  };
}

export function cleanFilter(value: string): string | undefined {
  const trimmed = value.trim();
  return trimmed.length === 0 ? undefined : trimmed;
}

export function hasBoundedScope(filters: DriftFilters): boolean {
  return [filters.scopeId, filters.accountId, filters.projectId, filters.subscriptionId].some(
    (value) => value.trim() !== "",
  );
}

export function shouldLoadAwsSurfaces(filters: DriftFilters): boolean {
  return (
    filters.provider === "aws" ||
    filters.accountId.trim() !== "" ||
    filters.scopeId.trim().startsWith("aws:")
  );
}
