// api/catalogWorkbenchTypes.ts
// Wire and normalized types for the live /catalog workbench endpoints (#12801):
//   - GET /api/v0/service-catalog/correlations
//   - GET /api/v0/codeowners/ownership (bulk & single-repository modes)

import type { EshuTruth } from "./envelope";
import type { ServiceRow } from "../console/types";

export interface CatalogSectionPage<TData> {
  readonly data: TData;
  readonly truth: EshuTruth | null;
}

export interface CatalogInventoryQuery {
  readonly limit?: number;
  readonly offset?: number;
}

export interface CatalogInventoryPageData {
  readonly count: number;
  readonly limit: number;
  readonly limitations: readonly string[];
  readonly nextOffset: number | null;
  readonly offset: number;
  readonly services: readonly ServiceRow[];
  readonly truncated: boolean;
  readonly workloadsTruncated: boolean;
}

export interface CatalogCorrelationsQuery {
  readonly afterCorrelationId?: string;
  readonly driftStatus?: string;
  readonly entityRef?: string;
  readonly limit?: number;
  readonly outcome?: string;
  readonly ownerRef?: string;
  readonly provider?: string;
  readonly repositoryId?: string;
  readonly scopeId?: string;
  readonly serviceId?: string;
  readonly workloadId?: string;
}

export interface CatalogCorrelationRow {
  readonly candidateRepositoryIds: readonly string[];
  readonly correlationId: string;
  readonly displayName: string;
  readonly driftKind: string;
  readonly driftStatus: string;
  readonly entityRef: string;
  readonly entityType: string;
  readonly evidenceFactIds: readonly string[];
  readonly lifecycle: string;
  readonly outcome: string;
  readonly ownerRef: string;
  readonly provenanceOnly: boolean;
  readonly provider: string;
  readonly reason: string;
  readonly repositoryId: string;
  readonly requiredAnchorKeys: readonly string[];
  readonly serviceId: string;
  readonly tier: string;
  readonly workloadId: string;
}

export interface CatalogLocalDescriptorFactRow {
  readonly entityRef: string;
  readonly factId: string;
  readonly factKind: string;
  readonly provider: string;
  readonly sourceUri: string;
}

export interface CatalogLocalDescriptorEvidenceData {
  readonly count: number;
  readonly facts: readonly CatalogLocalDescriptorFactRow[];
  readonly providers: readonly string[];
  readonly reason: string;
  readonly sourceUris: readonly string[];
  readonly state: string;
  readonly truncated: boolean;
}

export interface CatalogExternalCatalogEvidenceData {
  readonly count: number;
  readonly reason: string;
  readonly state: string;
  readonly truncated: boolean;
}

export interface CatalogEvidenceSummaryData {
  readonly externalCatalogConfirmation: CatalogExternalCatalogEvidenceData;
  readonly localDescriptors: CatalogLocalDescriptorEvidenceData;
  readonly reason: string;
}

export interface CatalogMissingEvidenceRow {
  readonly class: string;
  readonly reason: string;
}

export interface CatalogCorrelationsPageData {
  readonly correlations: readonly CatalogCorrelationRow[];
  readonly count: number;
  readonly evidenceSummary: CatalogEvidenceSummaryData | null;
  readonly limit: number;
  readonly missingEvidence: readonly CatalogMissingEvidenceRow[];
  readonly nextAfterCorrelationId: string | null;
  readonly truncated: boolean;
}

export interface CodeownersBulkQuery {
  readonly afterRepositoryId?: string;
  readonly limit?: number;
  readonly ownerRef?: string;
  readonly repositoryIds?: readonly string[];
}

export interface CodeownersPathOverrideRow {
  readonly orderIndex: number;
  readonly owners: readonly string[];
  readonly pattern: string;
  readonly sourcePath: string;
}

export interface CodeownersRepoSummaryRow {
  readonly defaultOwners: readonly string[];
  readonly hasCodeowners: boolean;
  readonly pathOverrideOwners: readonly CodeownersPathOverrideRow[];
  readonly repositoryId: string;
  readonly repositoryName: string;
  readonly ruleCount: number;
}

export interface CodeownersBulkPageData {
  readonly count: number;
  readonly limit: number;
  readonly nextAfterRepositoryId: string | null;
  readonly repositories: readonly CodeownersRepoSummaryRow[];
  readonly truncated: boolean;
}

export interface CodeownersRuleCursor {
  readonly afterOrderIndex: number;
  readonly afterPattern: string;
  readonly afterRef: string;
}

export interface CodeownersRepoRulesQuery {
  readonly cursor?: CodeownersRuleCursor;
  readonly limit?: number;
  readonly repositoryId: string;
}

export interface CodeownersRuleRow {
  readonly orderIndex: number;
  readonly ownerRef: string;
  readonly pattern: string;
  readonly sourcePath: string;
}

export interface EffectiveOwnerInfo {
  readonly ownerRef: string;
  readonly source: string;
}

export interface CodeownersRepoRulesPageData {
  readonly count: number;
  readonly defaultOwners: readonly string[];
  readonly effectiveOwner: EffectiveOwnerInfo | null;
  readonly limit: number;
  readonly nextCursor: CodeownersRuleCursor | null;
  readonly ownership: readonly CodeownersRuleRow[];
  readonly repositoryId: string;
  readonly truncated: boolean;
}
