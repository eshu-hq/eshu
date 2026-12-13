// api/terraformCatalogTypes.ts
// Console-side shapes for GET /api/v0/terraform/providers and
// GET /api/v0/terraform/modules (#12728). Field names follow the Go contract in
// go/internal/query/openapi/paths/iac/terraform_catalog.go and the storage rows
// in go/internal/storage/postgres/terraform/catalog/types.go.
import type { FreshnessState, TruthLevel } from "./envelope";

export type TerraformProviderSourceKind =
  | "lockfile"
  | "required_providers"
  | "provider_block"
  | "applied_state";
export type TerraformProviderGroupBy = "none" | "provider_source" | "version" | "repo";
export type TerraformModuleSourceKind = "registry" | "git" | "local";
export type TerraformModuleGroupBy = "none" | "source" | "source_version" | "repo";

export const TERRAFORM_PROVIDER_SOURCE_KINDS: readonly TerraformProviderSourceKind[] = [
  "lockfile",
  "required_providers",
  "provider_block",
  "applied_state",
];
export const TERRAFORM_PROVIDER_GROUP_BY: readonly TerraformProviderGroupBy[] = [
  "none",
  "provider_source",
  "version",
  "repo",
];
export const TERRAFORM_MODULE_SOURCE_KINDS: readonly TerraformModuleSourceKind[] = [
  "registry",
  "git",
  "local",
];
export const TERRAFORM_MODULE_GROUP_BY: readonly TerraformModuleGroupBy[] = [
  "none",
  "source",
  "source_version",
  "repo",
];

/** Version-skew comparison; the union makes sending both bounds impossible. */
export type TerraformVersionComparison =
  | { readonly mode: "version_below"; readonly version: string }
  | { readonly mode: "major_below"; readonly major: number };

export interface TerraformProviderQuery {
  readonly providerSource?: string;
  readonly repoId?: string;
  readonly sourceKind?: TerraformProviderSourceKind;
  readonly comparison?: TerraformVersionComparison;
  readonly groupBy?: TerraformProviderGroupBy;
  readonly limit?: number;
  readonly cursor?: string | null;
}

export interface TerraformModuleQuery {
  readonly source?: string;
  readonly sourceKind?: TerraformModuleSourceKind;
  readonly versionBelow?: string;
  readonly repoId?: string;
  readonly groupBy?: TerraformModuleGroupBy;
  readonly limit?: number;
  readonly cursor?: string | null;
}

export interface TerraformSemver {
  readonly rawVersion: string;
  readonly specKind: string;
  readonly versionMajor: number | null;
  readonly versionMinor: number | null;
  readonly versionPatch: number | null;
}

export interface TerraformProviderRow extends TerraformSemver {
  readonly scopeId: string;
  readonly generationId: string;
  readonly repoId: string;
  readonly relativePath: string;
  readonly lineNumber: number;
  readonly providerName: string;
  readonly providerSource: string;
  readonly sourceKind: string;
  readonly constraints: string;
  readonly hashCount: number;
  readonly providerAlias: string;
  readonly updatedAt: string;
}

export interface TerraformProviderGroup extends TerraformSemver {
  readonly providerSource: string;
  readonly repoId: string;
  readonly declarationCount: number;
  readonly repoCount: number;
  readonly exactCount: number;
  readonly sourceKinds: readonly string[];
  readonly minVersion: string;
  readonly maxVersion: string;
}

export interface TerraformModuleRow extends TerraformSemver {
  readonly scopeId: string;
  readonly generationId: string;
  readonly repoId: string;
  readonly relativePath: string;
  readonly lineNumber: number;
  readonly moduleName: string;
  readonly source: string;
  readonly normalizedSource: string;
  readonly sourceKind: string;
  readonly resolvedRepoId: string;
  readonly consumerCount: number;
  readonly updatedAt: string;
}

export interface TerraformModuleGroup extends TerraformSemver {
  readonly normalizedSource: string;
  readonly sourceKind: string;
  readonly repoId: string;
  readonly declarationCount: number;
  readonly consumerCount: number;
  readonly resolvedRepoId: string;
}

export interface TerraformExcludedSummary {
  readonly total: number;
  readonly bySpecKind: Readonly<Record<string, number>>;
}

export interface TerraformCatalogTruth {
  readonly capability: string;
  readonly freshness: FreshnessState;
  readonly level: TruthLevel;
  readonly profile: string;
}

export interface TerraformCatalogPage<R, G, B extends string> {
  readonly rows: readonly R[];
  readonly groups: readonly G[];
  readonly groupBy: B;
  readonly count: number;
  readonly limit: number;
  readonly truncated: boolean;
  readonly nextCursor: string | null;
  readonly filters: Readonly<Record<string, string>>;
  readonly excluded: TerraformExcludedSummary;
  readonly partialReasons: readonly string[];
  readonly truth: TerraformCatalogTruth | null;
}

export type TerraformProviderPage = TerraformCatalogPage<
  TerraformProviderRow,
  TerraformProviderGroup,
  TerraformProviderGroupBy
>;
export type TerraformModulePage = TerraformCatalogPage<
  TerraformModuleRow,
  TerraformModuleGroup,
  TerraformModuleGroupBy
>;
