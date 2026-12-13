// api/imageWorkbenchTypes.ts
// Domain, query, and wire types for the 5 Go container-image endpoints:
//   - GET /api/v0/images
//   - GET /api/v0/images/tag-history
//   - GET /api/v0/supply-chain/container-images/identities/count
//   - GET /api/v0/supply-chain/container-images/identities/inventory
//   - GET /api/v0/supply-chain/container-images/identities

import type { EshuTruth } from "./envelope";
import type { ImageRow } from "./imageInventory";

export type ImageIdentityOutcome = "exact_digest" | "tag_resolved";
export type ImageIdentityGroupBy = "outcome" | "identity_strength" | "repository_id";

export interface ImageSectionPage<TData> {
  readonly data: TData;
  readonly truth: EshuTruth | null;
}

export interface ImagesListQuery {
  readonly digest?: string;
  readonly limit?: number;
  readonly offset?: number;
  readonly repositoryId?: string;
  readonly tag?: string;
}

export interface ImagesListPageData {
  readonly count: number;
  readonly images: readonly ImageRow[];
  readonly limit: number;
  readonly nextOffset: number | null;
  readonly offset: number;
  readonly truncated: boolean;
}

export interface ImageTagHistoryQuery {
  readonly cursor?: string;
  readonly limit?: number;
  readonly repositoryId: string;
  readonly tag: string;
}

export interface ImageTagHistoryRow {
  readonly firstObservedAt: string;
  readonly identityStrength: string;
  readonly mutated: boolean;
  readonly previousDigest: string;
  readonly repositoryId: string;
  readonly resolvedDigest: string;
  readonly tag: string;
}

export interface ImageTagHistoryPageData {
  readonly count: number;
  readonly grantFiltered: boolean;
  readonly history: readonly ImageTagHistoryRow[];
  readonly imageRef: string;
  readonly limit: number;
  readonly nextCursor: string | null;
  readonly repositoryId: string;
  readonly tag: string;
  readonly truncated: boolean;
}

export interface ImageIdentityAggregateQuery {
  readonly digest?: string;
  readonly imageRef?: string;
  readonly outcome?: string;
  readonly repositoryId?: string;
  readonly sourceRepositoryId?: string;
}

export interface ImageIdentitySourceBridge {
  readonly imageRepositoryIds: readonly string[];
  readonly missingEvidence: readonly string[];
  readonly sourceRepositoryId: string;
  readonly warnings: readonly string[];
}

export interface ImageIdentityCountData {
  readonly byIdentityStrength: Readonly<Record<string, number>>;
  readonly byOutcome: Readonly<Record<string, number>>;
  readonly scope: Readonly<Record<string, string>>;
  readonly sourceBridge: ImageIdentitySourceBridge | null;
  readonly totalIdentities: number;
}

export interface ImageIdentityInventoryQuery extends ImageIdentityAggregateQuery {
  readonly groupBy?: ImageIdentityGroupBy;
  readonly limit?: number;
  readonly offset?: number;
}

export interface ImageIdentityInventoryBucket {
  readonly count: number;
  readonly dimension: string;
  readonly value: string;
}

export interface ImageIdentityInventoryData {
  readonly buckets: readonly ImageIdentityInventoryBucket[];
  readonly count: number;
  readonly groupBy: ImageIdentityGroupBy;
  readonly limit: number;
  readonly nextOffset: number | null;
  readonly offset: number;
  readonly scope: Readonly<Record<string, string>>;
  readonly truncated: boolean;
}

export interface ImageIdentitiesListQuery extends ImageIdentityAggregateQuery {
  readonly afterIdentityId?: string;
  readonly limit?: number;
}

export interface ImageIdentityRow {
  readonly canonicalId: string;
  readonly canonicalWrites: number;
  readonly digest: string;
  readonly evidenceFactIds: readonly string[];
  readonly identityId: string;
  readonly identityStrength: string;
  readonly imageRef: string;
  readonly missingEvidence: readonly string[];
  readonly outcome: string;
  readonly reason: string;
  readonly repositoryId: string;
  readonly serviceIds: readonly string[];
  readonly sourceConfidence: string;
  readonly sourceFreshness: string;
  readonly sourceLayers: readonly string[];
  readonly sourceRepositoryIds: readonly string[];
  readonly sourceRevision: string;
  readonly sourceRevisionProvenance: string;
  readonly workloadIds: readonly string[];
}

export interface ImageIdentitiesPageData {
  readonly count: number;
  readonly identities: readonly ImageIdentityRow[];
  readonly limit: number;
  readonly nextCursor: string | null;
  readonly sourceBridge: ImageIdentitySourceBridge | null;
  readonly truncated: boolean;
}

export interface ImagesListWire {
  readonly count?: number;
  readonly images?: readonly Record<string, unknown>[];
  readonly limit?: number;
  readonly next_cursor?: { readonly offset?: number };
  readonly offset?: number;
  readonly truncated?: boolean;
}

export interface TagHistoryRowWire {
  readonly first_observed_at?: string;
  readonly identity_strength?: string;
  readonly mutated?: boolean;
  readonly previous_digest?: string;
  readonly repository_id?: string;
  readonly resolved_digest?: string;
  readonly tag?: string;
}

export interface TagHistoryWire {
  readonly count?: number;
  readonly grant_filtered?: boolean;
  readonly image_ref?: string;
  readonly limit?: number;
  readonly next_cursor?: string;
  readonly repository_id?: string;
  readonly tag?: string;
  readonly tag_history?: readonly TagHistoryRowWire[];
  readonly truncated?: boolean;
}

export interface SourceBridgeWire {
  readonly image_repository_ids?: readonly string[];
  readonly missing_evidence?: readonly string[];
  readonly source_repository_id?: string;
  readonly warnings?: readonly string[];
}

export interface IdentityCountWire {
  readonly by_identity_strength?: Readonly<Record<string, unknown>>;
  readonly by_outcome?: Readonly<Record<string, unknown>>;
  readonly scope?: Readonly<Record<string, unknown>>;
  readonly source_bridge?: SourceBridgeWire;
  readonly total_identities?: number;
}

export interface IdentityInventoryBucketWire {
  readonly count?: number;
  readonly dimension?: string;
  readonly value?: string;
}

export interface IdentityInventoryWire {
  readonly buckets?: readonly IdentityInventoryBucketWire[];
  readonly count?: number;
  readonly group_by?: string;
  readonly limit?: number;
  readonly next_offset?: number | null;
  readonly offset?: number;
  readonly scope?: Readonly<Record<string, unknown>>;
  readonly truncated?: boolean;
}

export interface IdentityRowWire {
  readonly canonical_id?: string;
  readonly canonical_writes?: number;
  readonly digest?: string;
  readonly evidence_fact_ids?: readonly string[];
  readonly identity_id?: string;
  readonly identity_strength?: string;
  readonly image_ref?: string;
  readonly missing_evidence?: readonly string[];
  readonly outcome?: string;
  readonly reason?: string;
  readonly repository_id?: string;
  readonly service_ids?: readonly string[];
  readonly source_confidence?: string;
  readonly source_freshness?: string;
  readonly source_layers?: readonly string[];
  readonly source_repository_ids?: readonly string[];
  readonly source_revision?: string;
  readonly source_revision_provenance?: string;
  readonly workload_ids?: readonly string[];
}

export interface IdentitiesListWire {
  readonly count?: number;
  readonly identities?: readonly IdentityRowWire[];
  readonly limit?: number;
  readonly next_cursor?: { readonly after_identity_id?: string };
  readonly source_bridge?: SourceBridgeWire;
  readonly truncated?: boolean;
}
