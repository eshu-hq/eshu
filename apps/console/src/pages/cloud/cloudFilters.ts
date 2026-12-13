// pages/cloud/cloudFilters.ts
// URL-synced filter and tab state for the Cloud workbench (#12705). The URL is
// the single source of truth: the shell derives the active tab and applied
// filters from search params on every render and writes them back on change,
// so every view is linkable and nothing is mirrored into component state.
import {
  CLOUD_MANAGEMENT_ORIGINS,
  isSendableCloudQuery,
  type CloudManagementOrigin,
  type CloudResourceFilter,
} from "../../api/cloudResources";

export type CloudTab = "resources" | "inventory" | "topology";

export const CLOUD_TABS: ReadonlyArray<{ readonly id: CloudTab; readonly label: string }> = [
  { id: "resources", label: "Resources" },
  { id: "inventory", label: "Canonical Inventory" },
  { id: "topology", label: "Topology" },
];

// CloudFilters is the applied, server-side filter set. Empty strings mean
// "no filter"; managementOrigin is restricted to the server's closed set.
export interface CloudFilters {
  readonly q: string;
  readonly provider: string;
  readonly resourceType: string;
  readonly region: string;
  readonly accountId: string;
  readonly managementOrigin: CloudManagementOrigin | "";
  readonly owningRepoId: string;
}

export type CloudFilterField = keyof CloudFilters;

export const EMPTY_CLOUD_FILTERS: CloudFilters = {
  q: "",
  provider: "",
  resourceType: "",
  region: "",
  accountId: "",
  managementOrigin: "",
  owningRepoId: "",
};

// FILTER_PARAMS maps each filter to its URL (and API) parameter name, in the
// stable order used for keys and URLs.
export const FILTER_PARAMS: ReadonlyArray<readonly [CloudFilterField, string]> = [
  ["q", "q"],
  ["provider", "provider"],
  ["resourceType", "resource_type"],
  ["region", "region"],
  ["accountId", "account_id"],
  ["managementOrigin", "management_origin"],
  ["owningRepoId", "owning_repo_id"],
];

export function parseManagementOrigin(value: string): CloudManagementOrigin | "" {
  const normalized = value.trim().toLowerCase();
  return CLOUD_MANAGEMENT_ORIGINS.find((origin) => origin === normalized) ?? "";
}

// normalizeCloudFilters trims every field and drops values the server would
// reject (an unknown origin, or a 1-2 character q).
export function normalizeCloudFilters(filters: CloudFilters): CloudFilters {
  const q = filters.q.trim();
  return {
    q: isSendableCloudQuery(q) ? q : "",
    provider: filters.provider.trim(),
    resourceType: filters.resourceType.trim(),
    region: filters.region.trim(),
    accountId: filters.accountId.trim(),
    managementOrigin: parseManagementOrigin(filters.managementOrigin),
    owningRepoId: filters.owningRepoId.trim(),
  };
}

export function filtersFromParams(params: URLSearchParams): CloudFilters {
  const read = (name: string): string => params.get(name) ?? "";
  return normalizeCloudFilters({
    q: read("q"),
    provider: read("provider"),
    resourceType: read("resource_type"),
    region: read("region"),
    accountId: read("account_id"),
    managementOrigin: parseManagementOrigin(read("management_origin")),
    owningRepoId: read("owning_repo_id"),
  });
}

export function activeCloudTab(params: URLSearchParams): CloudTab {
  const tab = params.get("tab");
  return tab === "inventory" || tab === "topology" ? tab : "resources";
}

// cloudSearchParams builds the URL for a tab and filter set. The default tab
// is omitted so /cloud stays the canonical Resources URL.
export function cloudSearchParams(tab: CloudTab, filters: CloudFilters): URLSearchParams {
  const params = new URLSearchParams();
  if (tab !== "resources") params.set("tab", tab);
  const normalized = normalizeCloudFilters(filters);
  for (const [field, name] of FILTER_PARAMS) {
    if (normalized[field] !== "") params.set(name, normalized[field]);
  }
  return params;
}

// cloudFilterKey is a stable string for a filter set, used as a hook
// dependency and a remount key so object identity never triggers refetches.
export function cloudFilterKey(filters: CloudFilters): string {
  const normalized = normalizeCloudFilters(filters);
  return FILTER_PARAMS.map(([field]) => normalized[field]).join("\u0000");
}

export function hasActiveCloudFilters(filters: CloudFilters): boolean {
  return FILTER_PARAMS.some(([field]) => filters[field] !== "");
}

// toggleCloudFilter sets a facet value, or clears it when it is already set.
export function toggleCloudFilter(
  filters: CloudFilters,
  field: Exclude<CloudFilterField, "managementOrigin">,
  value: string,
): CloudFilters {
  return { ...filters, [field]: filters[field] === value ? "" : value };
}

// cloudResourceFilter converts applied filters into the API loader filter.
export function cloudResourceFilter(filters: CloudFilters): CloudResourceFilter {
  const normalized = normalizeCloudFilters(filters);
  return {
    q: normalized.q || undefined,
    provider: normalized.provider || undefined,
    resourceType: normalized.resourceType || undefined,
    region: normalized.region || undefined,
    accountId: normalized.accountId || undefined,
    managementOrigin: normalized.managementOrigin || undefined,
    owningRepoId: normalized.owningRepoId || undefined,
  };
}
