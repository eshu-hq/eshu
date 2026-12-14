// api/deadCodeWorkbenchTypes.ts
// Wire-faithful TypeScript contracts for POST /api/v0/code/dead-code/cross-repo
// and POST /api/v0/code/dead-code/investigate (#12806).

import type { DeadCodeTruth } from "./deadCode";

export type CrossRepoEvidenceDetail = "full" | "handles";

export type CrossRepoBucketKey = "dead" | "live_by_consumer" | "unknown" | "suppressed";

export type InvestigationBucketKey = "cleanup_ready" | "ambiguous" | "suppressed";

export interface DeadCodeSourceHandle {
  readonly endLine: number;
  readonly entityId: string;
  readonly relativePath: string;
  readonly repoId: string;
  readonly startLine: number;
}

export interface CrossRepoDeadCodeQuery {
  readonly consumerRepoIds?: readonly string[];
  readonly evidenceDetail?: CrossRepoEvidenceDetail;
  readonly excludeDecoratedWith?: readonly string[];
  readonly language?: string;
  readonly limit: number;
  readonly offset?: number;
  readonly repoId: string;
}

export interface CrossRepoConsumerEvidenceItem {
  readonly ambiguous: boolean;
  readonly citation: string;
  readonly confidence: number | null;
  readonly confidenceLabel: string;
  readonly consumerEntityId: string;
  readonly consumerRepoId: string;
  readonly consumerRepoName: string;
  readonly depth: number | null;
  readonly evidenceFamily: string;
  readonly generationId: string;
  readonly generationStatus: string;
  readonly itemCount: number | null;
  readonly needsEvidence: boolean;
  readonly observedAt: string;
  readonly reason: string;
  readonly relationshipType: string;
  readonly resolutionMethod: string;
}

export interface CrossRepoCandidateRow {
  readonly bucket: CrossRepoBucketKey;
  readonly classification: string;
  readonly confidenceLabel: string;
  readonly consumerEvidence: readonly CrossRepoConsumerEvidenceItem[];
  readonly consumerEvidenceCount: number;
  readonly consumerEvidenceGroupCount: number | null;
  readonly consumerEvidenceHandlesTruncated: boolean;
  readonly consumerEvidenceSource: "entity" | "repository_boundary" | "";
  readonly docstringClipped: boolean;
  readonly docstringTotalBytes: number | null;
  readonly endLine: number;
  readonly entityId: string;
  readonly evidenceCitations: readonly string[];
  readonly filePath: string;
  readonly hiddenConsumerEvidenceCount: number;
  readonly labels: readonly string[];
  readonly language: string;
  readonly name: string;
  readonly needsEvidenceReasons: readonly string[];
  readonly repoId: string;
  readonly repoName: string;
  readonly sourceHandle: DeadCodeSourceHandle | null;
  readonly startLine: number;
  readonly suppressionReasons: readonly string[];
  readonly testOnlyConsumers: boolean;
}

export interface CrossRepoIncompleteGap {
  readonly generationId: string;
  readonly nextStep: string;
  readonly reason: string;
  readonly repositoryId: string;
  readonly retryable: boolean;
  readonly state: string;
}

export interface CrossRepoConsumerCoverage {
  readonly complete: boolean;
  readonly coverageSummary: string;
  readonly incomplete: readonly CrossRepoIncompleteGap[];
  readonly incompleteRepoIds: readonly string[];
  readonly incompleteTruncated: boolean;
  readonly retryable: boolean;
}

export interface CrossRepoBucketCounts {
  readonly dead: number;
  readonly liveByConsumer: number;
  readonly suppressed: number;
  readonly suppressedTruncated: boolean;
  readonly unknown: number;
}

export interface CrossRepoDeadCodePage {
  readonly analysis: Readonly<Record<string, unknown>>;
  readonly boundaryConsumerEvidence: readonly CrossRepoConsumerEvidenceItem[];
  readonly boundaryConsumerEvidenceCount: number;
  readonly boundaryConsumerEvidenceTruncated: boolean;
  readonly bucketCounts: CrossRepoBucketCounts;
  readonly buckets: {
    readonly dead: readonly CrossRepoCandidateRow[];
    readonly liveByConsumer: readonly CrossRepoCandidateRow[];
    readonly suppressed: readonly CrossRepoCandidateRow[];
    readonly unknown: readonly CrossRepoCandidateRow[];
  };
  readonly candidateScanLimit: number;
  readonly candidateScanPages: number;
  readonly candidateScanRows: number;
  readonly candidateScanTruncated: boolean;
  readonly consumerCoverage: CrossRepoConsumerCoverage | null;
  readonly consumerRepoIds: readonly string[];
  readonly displayTruncated: boolean;
  readonly docstringClippedRows: number;
  readonly evidenceDetail: CrossRepoEvidenceDetail;
  readonly evidenceDetailDrilldown: Readonly<Record<string, string>>;
  readonly hasMore: boolean;
  readonly language: string;
  readonly limit: number;
  readonly nextOffset: number | null;
  readonly offset: number;
  readonly queryShape: string;
  readonly repoId: string;
  readonly suppressedLimit: number;
  readonly suppressedTruncated: boolean;
  readonly truncated: boolean;
  readonly truth: DeadCodeTruth;
}

export interface DeadCodeInvestigationQuery {
  readonly excludeDecoratedWith?: readonly string[];
  readonly language?: string;
  readonly limit: number;
  readonly offset?: number;
  readonly repoId?: string;
}

export interface InvestigationCandidateRow {
  readonly ambiguityReasons: readonly string[];
  readonly bucket: InvestigationBucketKey;
  readonly classification: string;
  readonly docstringClipped: boolean;
  readonly docstringTotalBytes: number | null;
  readonly endLine: number;
  readonly entityId: string;
  readonly filePath: string;
  readonly labels: readonly string[];
  readonly language: string;
  readonly name: string;
  readonly permissionHiddenConsumer: boolean;
  readonly repoId: string;
  readonly repoName: string;
  readonly sourceHandle: DeadCodeSourceHandle | null;
  readonly startLine: number;
  readonly suppressionReasons: readonly string[];
  readonly weakIncomingMethod: string;
  readonly weakIncomingOnly: boolean;
}

export interface InvestigationCoverage {
  readonly activeCandidatesSeen: number;
  readonly candidateScanLimit: number;
  readonly candidateScanPages: number;
  readonly candidateScanRows: number;
  readonly candidateScanTruncated: boolean;
  readonly contentCoverageAvailable: boolean;
  readonly contentLastIndexedAt: string;
  readonly fileCount: number | null;
  readonly freshnessState: string;
  readonly language: string;
  readonly limit: number;
  readonly nextOffset: number | null;
  readonly offset: number;
  readonly pagingMode: string;
  readonly queryShape: string;
  readonly repoId: string;
  readonly scopeType: string;
  readonly suppressedLimit: number;
  readonly suppressedTruncated: boolean;
  readonly truncated: boolean;
}

export interface InvestigationRootPolicy {
  readonly frameworkRootsFromParserMetadata: number;
  readonly frameworkRootsFromSourceFallback: number;
  readonly generatedCodeExcluded: boolean;
  readonly goSemanticRootsFromParserMetadata: number;
  readonly modeledEntrypoints: readonly string[];
  readonly modeledFrameworkRoots: readonly string[];
  readonly modeledPublicApi: readonly string[];
  readonly requiresSourceBeforeCleanupDecision: boolean;
  readonly rootCategoriesUsed: readonly string[];
  readonly rootsSkippedMissingSource: number;
  readonly testsExcluded: boolean;
}

export interface InvestigationNextCall {
  readonly arguments: Readonly<Record<string, unknown>>;
  readonly reason: string;
  readonly tool: string;
}

export interface InvestigationBucketCounts {
  readonly ambiguous: number;
  readonly cleanupReady: number;
  readonly suppressed: number;
  readonly suppressedTruncated: boolean;
}

export interface DeadCodeInvestigationPage {
  readonly analysis: Readonly<Record<string, unknown>>;
  readonly bucketCounts: InvestigationBucketCounts;
  readonly buckets: {
    readonly ambiguous: readonly InvestigationCandidateRow[];
    readonly cleanupReady: readonly InvestigationCandidateRow[];
    readonly suppressed: readonly InvestigationCandidateRow[];
  };
  readonly candidateScanLimit: number;
  readonly candidateScanPages: number;
  readonly candidateScanRows: number;
  readonly candidateScanTruncated: boolean;
  readonly coverage: InvestigationCoverage;
  readonly displayTruncated: boolean;
  readonly docstringClippedRows: number;
  readonly exactnessBlockers: Readonly<Record<string, readonly string[]>>;
  readonly hasMore: boolean;
  readonly language: string;
  readonly languageMaturity: Readonly<Record<string, string>>;
  readonly limit: number;
  readonly nextOffset: number | null;
  readonly observedExactnessBlockers: Readonly<Record<string, readonly string[]>>;
  readonly offset: number;
  readonly recommendedNextCalls: readonly InvestigationNextCall[];
  readonly repoId: string;
  readonly rootPolicy: InvestigationRootPolicy;
  readonly suppressedLimit: number;
  readonly suppressedTruncated: boolean;
  readonly truncated: boolean;
  readonly truth: DeadCodeTruth;
}
