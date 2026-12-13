// pages/iac/terraformCatalogFilters.ts
// Draft/applied filter state for the Provider and Module catalog tabs
// (#12728). The draft keeps one comparison mode, so the UI can only ever send
// version_below or major_below, and a bound is validated before it is applied
// so a malformed bound shows inline instead of as a 400.
import { isTerraformMajorBound, isTerraformVersionBound } from "../../api/terraformCatalog";
import type {
  TerraformModuleGroupBy,
  TerraformModuleQuery,
  TerraformModuleSourceKind,
  TerraformProviderGroupBy,
  TerraformProviderQuery,
  TerraformProviderSourceKind,
} from "../../api/terraformCatalogTypes";

export const CATALOG_PAGE_LIMIT = 50;

export type ProviderComparisonMode = "none" | "version_below" | "major_below";

export interface ProviderCatalogFilters {
  readonly providerSource: string;
  readonly sourceKind: TerraformProviderSourceKind | "";
  readonly repoId: string;
  readonly comparison: ProviderComparisonMode;
  readonly bound: string;
  readonly groupBy: TerraformProviderGroupBy;
}

export interface ModuleCatalogFilters {
  readonly source: string;
  readonly sourceKind: TerraformModuleSourceKind | "";
  readonly repoId: string;
  readonly versionBelow: string;
  readonly groupBy: TerraformModuleGroupBy;
}

export const EMPTY_PROVIDER_FILTERS: ProviderCatalogFilters = {
  bound: "",
  comparison: "none",
  groupBy: "none",
  providerSource: "",
  repoId: "",
  sourceKind: "",
};

export const EMPTY_MODULE_FILTERS: ModuleCatalogFilters = {
  groupBy: "none",
  repoId: "",
  source: "",
  sourceKind: "",
  versionBelow: "",
};

export const PROVIDER_GROUP_LABELS: Readonly<Record<TerraformProviderGroupBy, string>> = {
  none: "Declarations",
  provider_source: "Provider source",
  repo: "Repository",
  version: "Version",
};

export const MODULE_GROUP_LABELS: Readonly<Record<TerraformModuleGroupBy, string>> = {
  none: "Declarations",
  repo: "Repository",
  source: "Source",
  source_version: "Source and version",
};

/** Validation message for a provider draft, or null when it can be applied. */
export function providerFilterError(filters: ProviderCatalogFilters): string | null {
  if (filters.comparison === "version_below" && !isTerraformVersionBound(filters.bound)) {
    return "Version bound must be digits separated by dots, such as 5, 5.10, or 5.10.3.";
  }
  if (filters.comparison === "major_below" && !isTerraformMajorBound(filters.bound)) {
    return "Major version bound must be a non-negative integer.";
  }
  return null;
}

/** Validation message for a module draft, or null when it can be applied. */
export function moduleFilterError(filters: ModuleCatalogFilters): string | null {
  if (filters.versionBelow.trim() !== "" && !isTerraformVersionBound(filters.versionBelow)) {
    return "Version bound must be digits separated by dots, such as 5, 5.10, or 5.10.3.";
  }
  return null;
}

export function providerCatalogQuery(
  filters: ProviderCatalogFilters,
  cursor: string | null,
): TerraformProviderQuery {
  const bound = filters.bound.trim();
  return {
    comparison:
      filters.comparison === "version_below"
        ? { mode: "version_below", version: bound }
        : filters.comparison === "major_below"
          ? { major: Number(bound), mode: "major_below" }
          : undefined,
    cursor,
    groupBy: filters.groupBy,
    limit: CATALOG_PAGE_LIMIT,
    providerSource: filters.providerSource,
    repoId: filters.repoId,
    sourceKind: filters.sourceKind === "" ? undefined : filters.sourceKind,
  };
}

export function moduleCatalogQuery(
  filters: ModuleCatalogFilters,
  cursor: string | null,
): TerraformModuleQuery {
  return {
    cursor,
    groupBy: filters.groupBy,
    limit: CATALOG_PAGE_LIMIT,
    repoId: filters.repoId,
    source: filters.source,
    sourceKind: filters.sourceKind === "" ? undefined : filters.sourceKind,
    versionBelow: filters.versionBelow,
  };
}

/** Stable identity of an applied filter set; used as the pager scope key. */
export function catalogScopeKey(filters: object, retry: number): string {
  return `${JSON.stringify(filters, Object.keys(filters).sort())}\u0002${retry}`;
}

/** Display form of a semver triple, for rows whose raw version is empty. */
export function semverLabel(raw: string, major: number | null, minor: number | null): string {
  if (raw !== "") return raw;
  if (major === null) return "—";
  return minor === null ? `${major}` : `${major}.${minor}`;
}
