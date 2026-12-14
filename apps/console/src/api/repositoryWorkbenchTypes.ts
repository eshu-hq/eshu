// api/repositoryWorkbenchTypes.ts
// UI-facing shapes for the server-paginated /repositories workbench reads
// (#12804). Wire contracts live in go/internal/query/openapi/paths/repository/.

import type { EshuTruth } from "./envelope";

export interface WorkbenchPage<TData> {
  readonly data: TData;
  readonly truth: EshuTruth | null;
}

// GET /api/v0/repositories/language-inventory (offset, lower-bound totals).
export interface LanguageInventoryRow {
  readonly language: string;
  readonly repositoryCount: number;
  readonly fileCount: number;
  readonly lastIndexedAt: string | null;
}

export interface LanguageInventoryPage {
  readonly languages: readonly LanguageInventoryRow[];
  readonly limit: number;
  readonly offset: number;
  readonly truncated: boolean;
  readonly nextOffset: number | null;
}

// GET /api/v0/repositories/by-language (offset, exact repository_count).
export interface LanguageRepositoryRow {
  readonly id: string;
  readonly name: string;
  readonly repoSlug: string;
  readonly fileCount: number | null;
  readonly languages: readonly { readonly language: string; readonly fileCount: number }[];
  readonly lastIndexedAt: string | null;
}

export interface RepositoriesByLanguagePage {
  readonly language: string;
  readonly normalizedLanguages: readonly string[];
  readonly repositoryCount: number;
  readonly fileCount: number;
  readonly lastIndexedAt: string | null;
  readonly repositories: readonly LanguageRepositoryRow[];
  readonly limit: number;
  readonly offset: number;
  readonly truncated: boolean;
  readonly nextOffset: number | null;
}

// GET /api/v0/repository/manifest-dependencies (keyset pair cursor).
export type ManifestDependencyScope = "runtime" | "dev" | "test";

export interface ManifestDependencyCursor {
  readonly afterObservedAt: string;
  readonly afterFactId: string;
}

export interface ManifestDependencyRow {
  readonly packageName: string;
  readonly declaredRange: string;
  readonly manifestFile: string;
  readonly ecosystem: string;
  readonly packageManager: string;
  readonly section: string;
  readonly scope: ManifestDependencyScope;
  readonly factId: string;
  readonly observedAt: string | null;
}

export interface ManifestDependenciesPage {
  readonly repositoryId: string;
  readonly dependencies: readonly ManifestDependencyRow[];
  readonly count: number;
  readonly limit: number;
  readonly truncated: boolean;
  readonly includeDevDependencies: boolean;
  readonly nextCursor: ManifestDependencyCursor | null;
  readonly freshnessState: "fresh" | "unavailable" | "";
}

// GET /api/v0/repositories/{repo_id}/deployed-infrastructure (opaque cursor).
export type DeployedInfraKind = "cloud_resource" | "terraform_state_resource" | "dns_record";

export interface DeployedInfraItem {
  readonly kind: DeployedInfraKind;
  readonly uid: string;
  readonly name: string;
  readonly resourceType: string;
  readonly provider: string;
  readonly accountId: string;
  readonly region: string;
  readonly environment: string;
  readonly state: string;
  readonly recordType: string;
  readonly provenanceHops: readonly string[];
}

export interface DeployedInfraSummary {
  readonly totalItems: number;
  readonly cloudResourceCount: number;
  readonly terraformStateResourceCount: number;
  readonly dnsRecordCount: number;
  // truncated is Go's hasMore || candidateCapReached, so it is NOT a
  // lower-bound signal on its own: more pages alone leave totalItems exact.
  readonly truncated: boolean;
  // totalIsLowerBound is true only when a per-leg candidate bound fired
  // (partial_reasons has candidate_cap_reached, or pagination reports
  // total_count_accuracy=lower_bound); only then is totalItems a minimum.
  readonly totalIsLowerBound: boolean;
}

export interface DeployedInfraPage {
  readonly repositoryId: string;
  readonly repositoryName: string;
  readonly items: readonly DeployedInfraItem[];
  readonly summary: DeployedInfraSummary | null;
  readonly limit: number;
  readonly truncated: boolean;
  readonly nextCursor: string;
  readonly partialReasons: readonly string[];
}

// GET /api/v0/repositories/{repo_id}/coverage.
export interface RepositoryCoverage {
  readonly completenessState: string;
  readonly graphAvailable: boolean;
  readonly serverContentAvailable: boolean;
  readonly graphGapCount: number;
  readonly contentGapCount: number;
  readonly fileCount: number;
  readonly entityCount: number;
  readonly contentLastIndexedAt: string;
  readonly languages: readonly { readonly language: string; readonly fileCount: number }[];
  readonly languagesTruncated: boolean;
}

// GET /api/v0/repositories/{repo_id}/context?evidence_detail=handles.
export interface RepositoryContextSummary {
  readonly fileCount: number | null;
  readonly workloadCount: number | null;
  readonly platformCount: number | null;
  readonly dependencyCount: number | null;
  readonly relationshipCount: number;
  readonly consumerCount: number;
  readonly languageBreakdown: readonly { readonly language: string; readonly count: number }[];
  readonly partialReasons: readonly string[];
}
