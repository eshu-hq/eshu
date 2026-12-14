// pages/catalog/catalogTabState.ts
// Shared tab definitions, URL query state helpers, cross-tab cleanup keys,
// and badge tone mappings for the 3-tab /catalog workbench (#12801).

export type CatalogBadgeTone = "neutral" | "teal" | "ember" | "crit" | "warn" | "violet";

export type CatalogTabId = "catalog" | "correlations" | "codeowners";

export interface CatalogTabDef {
  readonly description: string;
  readonly id: CatalogTabId;
  readonly label: string;
}

export const CATALOG_TABS: readonly CatalogTabDef[] = [
  {
    description: "Indexed services, repositories, and workloads from GET /api/v0/catalog",
    id: "catalog",
    label: "Catalog",
  },
  {
    description:
      "Service-catalog descriptor correlations, drift, local descriptors, and external confirmation",
    id: "correlations",
    label: "Correlations",
  },
  {
    description:
      "Bulk repository CODEOWNERS summaries, path overrides, and effective-owner precedence",
    id: "codeowners",
    label: "CODEOWNERS",
  },
];

// Query keys scoped to a single tab; cleared when switching tabs so filters
// never leak across tabs while preserving initial deep links.
export const TAB_SCOPED_QUERY_KEYS: readonly string[] = [
  "repository_id",
  "owner_ref",
  "service_id",
  "workload_id",
  "entity_ref",
  "scope_id",
  "provider",
  "outcome",
  "drift_status",
  "repository_ids",
  "limit",
  "offset",
];

export const CORRELATION_OUTCOME_OPTIONS: readonly {
  readonly id: string;
  readonly label: string;
}[] = [
  { id: "exact", label: "Exact" },
  { id: "derived", label: "Derived" },
  { id: "ambiguous", label: "Ambiguous" },
  { id: "unresolved", label: "Unresolved" },
  { id: "stale", label: "Stale" },
  { id: "rejected", label: "Rejected" },
];

export const CORRELATION_DRIFT_OPTIONS: readonly {
  readonly id: string;
  readonly label: string;
}[] = [
  { id: "matches", label: "Matches" },
  { id: "ambiguous", label: "Ambiguous" },
  { id: "missing", label: "Missing" },
  { id: "stale", label: "Stale" },
  { id: "rejected", label: "Rejected" },
];

export const CATALOG_LIMIT_OPTIONS: readonly number[] = [10, 25, 50, 100, 200];

export function parseCatalogTab(raw: string | null): CatalogTabId {
  switch (raw?.trim().toLowerCase()) {
    case "correlations":
      return "correlations";
    case "codeowners":
      return "codeowners";
    default:
      return "catalog";
  }
}

export function buildCatalogTabSearch(
  current: URLSearchParams,
  nextTab: CatalogTabId,
): URLSearchParams {
  const next = new URLSearchParams(current);
  for (const key of TAB_SCOPED_QUERY_KEYS) {
    next.delete(key);
  }
  if (nextTab === "catalog") {
    next.delete("tab");
  } else {
    next.set("tab", nextTab);
  }
  return next;
}

export function parsePositiveLimit(raw: string | null, fallback: number, max: number): number {
  const trimmed = raw?.trim() ?? "";
  if (!/^\d+$/.test(trimmed)) return fallback;
  const parsed = Number.parseInt(trimmed, 10);
  if (parsed < 1 || parsed > max) return fallback;
  return parsed;
}

export function parseNonNegativeOffset(raw: string | null, max = 10000): number {
  const trimmed = raw?.trim() ?? "";
  if (!/^\d+$/.test(trimmed)) return 0;
  const parsed = Number.parseInt(trimmed, 10);
  if (parsed < 0 || parsed > max) return 0;
  return parsed;
}

export function outcomeTone(outcome: string): CatalogBadgeTone {
  switch (outcome.trim().toLowerCase()) {
    case "exact":
      return "teal";
    case "derived":
      return "violet";
    case "ambiguous":
    case "stale":
      return "warn";
    case "unresolved":
      return "ember";
    case "rejected":
      return "crit";
    default:
      return "neutral";
  }
}

export function driftTone(status: string): CatalogBadgeTone {
  switch (status.trim().toLowerCase()) {
    case "matches":
      return "teal";
    case "ambiguous":
    case "stale":
      return "warn";
    case "missing":
      return "ember";
    case "rejected":
      return "crit";
    default:
      return "neutral";
  }
}

export function evidenceStateTone(state: string): CatalogBadgeTone {
  switch (state.trim().toLowerCase()) {
    case "present":
      return "teal";
    case "missing":
    case "absent":
      return "warn";
    case "unavailable":
      return "crit";
    default:
      return "neutral";
  }
}

export function effectiveSourceTone(source: string): CatalogBadgeTone {
  switch (source.trim().toLowerCase()) {
    case "service_catalog":
      return "teal";
    case "codeowners":
      return "violet";
    default:
      return "neutral";
  }
}

export function effectiveSourceLabel(source: string): string {
  switch (source.trim().toLowerCase()) {
    case "service_catalog":
      return "Service catalog precedence";
    case "codeowners":
      return "CODEOWNERS fallback";
    default:
      return source || "Unresolved";
  }
}
