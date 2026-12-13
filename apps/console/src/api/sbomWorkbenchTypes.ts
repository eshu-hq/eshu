// api/sbomWorkbenchTypes.ts
// Wire and normalized types for all 4 Go supply-chain SBOM endpoints (#12782):
//   - GET /api/v0/supply-chain/sbom-attestations/attachments/count
//   - GET /api/v0/supply-chain/sbom-attestations/attachments/inventory
//   - GET /api/v0/supply-chain/sbom-attestations/attachments
//   - GET /api/v0/supply-chain/sbom-components

import type { EshuTruth } from "./envelope";

export const SBOM_ATTACHMENT_STATUSES = [
  "attached_verified",
  "attached_unverified",
  "attached_parse_only",
  "subject_mismatch",
  "ambiguous_subject",
  "unknown_subject",
  "unparseable",
] as const;

export type SbomAttachmentStatus = (typeof SBOM_ATTACHMENT_STATUSES)[number];

export const SBOM_ARTIFACT_KINDS = ["sbom", "attestation"] as const;
export type SbomArtifactKind = (typeof SBOM_ARTIFACT_KINDS)[number];

export const SBOM_INVENTORY_DIMENSIONS = [
  "subject_digest",
  "attachment_status",
  "artifact_kind",
] as const;

export type SbomInventoryDimension = (typeof SBOM_INVENTORY_DIMENSIONS)[number];

export interface SbomSectionPage<TData> {
  readonly data: TData;
  readonly truth: EshuTruth | null;
}

export interface SbomAttachmentScopeQuery {
  readonly artifactKind?: string;
  readonly attachmentStatus?: string;
  readonly documentDigest?: string;
  readonly documentId?: string;
  readonly repositoryId?: string;
  readonly serviceId?: string;
  readonly subjectDigest?: string;
  readonly workloadId?: string;
}

export interface SbomAttachmentInventoryQuery extends SbomAttachmentScopeQuery {
  readonly groupBy?: SbomInventoryDimension;
  readonly limit?: number;
  readonly offset?: number;
}

export interface SbomAttachmentsListQuery extends SbomAttachmentScopeQuery {
  readonly afterAttachmentId?: string;
  readonly limit?: number;
}

export interface SbomComponentsListQuery {
  readonly cursor?: string;
  readonly ecosystem?: string;
  readonly license?: string;
  readonly limit?: number;
  readonly packageName?: string;
  readonly purl?: string;
  readonly repositoryId?: string;
  readonly scopeId?: string;
  readonly subjectDigest?: string;
  readonly version?: string;
  readonly workloadId?: string;
}

export interface SbomAttachmentCountData {
  readonly byArtifactKind: Readonly<Record<string, number>>;
  readonly byAttachmentStatus: Readonly<Record<string, number>>;
  readonly missingEvidence: readonly string[];
  readonly scope: Readonly<Record<string, string>>;
  readonly totalAttachments: number;
}

export interface SbomInventoryBucket {
  readonly count: number;
  readonly dimension: string;
  readonly value: string;
}

export interface SbomAttachmentInventoryData {
  readonly buckets: readonly SbomInventoryBucket[];
  readonly count: number;
  readonly groupBy: string;
  readonly limit: number;
  readonly nextOffset: number | null;
  readonly offset: number;
  readonly scope: Readonly<Record<string, string>>;
  readonly truncated: boolean;
}

export interface SbomComponentEvidenceItem {
  readonly componentId: string;
  readonly cpe: string;
  readonly factId: string;
  readonly name: string;
  readonly purl: string;
  readonly version: string;
}

export interface SbomDependencyRelationshipItem {
  readonly factId: string;
  readonly fromComponentId: string;
  readonly relationshipOrigin: string;
  readonly relationshipType: string;
  readonly toComponentId: string;
}

export interface SbomExternalReferenceItem {
  readonly componentId: string;
  readonly factId: string;
  readonly referenceLocator: string;
  readonly referenceType: string;
  readonly referenceUrl: string;
}

export interface SbomSlsaMaterialItem {
  readonly digest: Readonly<Record<string, string>>;
  readonly uri: string;
}

export interface SbomSlsaProvenance {
  readonly builderId: string;
  readonly configSourceDigest: Readonly<Record<string, string>>;
  readonly configSourceEntryPoint: string;
  readonly configSourceUri: string;
  readonly materialCount: number;
  readonly materials: readonly SbomSlsaMaterialItem[];
  readonly materialsTruncated: boolean;
  readonly predicateType: string;
}

export interface SbomAttachmentDetailRow {
  readonly artifactKind: string;
  readonly attachmentId: string;
  readonly attachmentScope: string;
  readonly attachmentStatus: string;
  readonly canonicalWrites: number;
  readonly componentCount: number;
  readonly componentEvidenceTruncated: boolean;
  readonly components: readonly SbomComponentEvidenceItem[];
  readonly dependencyRelationshipCount: number;
  readonly dependencyRelationships: readonly SbomDependencyRelationshipItem[];
  readonly dependencyRelationshipsTruncated: boolean;
  readonly documentDigest: string;
  readonly documentId: string;
  readonly evidenceFactIds: readonly string[];
  readonly externalReferenceCount: number;
  readonly externalReferences: readonly SbomExternalReferenceItem[];
  readonly externalReferencesTruncated: boolean;
  readonly format: string;
  readonly missingEvidence: readonly string[];
  readonly parseStatus: string;
  readonly reason: string;
  readonly repositoryIds: readonly string[];
  readonly serviceIds: readonly string[];
  readonly slsaProvenance: SbomSlsaProvenance | null;
  readonly sourceConfidence: string;
  readonly sourceFreshness: string;
  readonly specVersion: string;
  readonly subjectDigest: string;
  readonly verificationPolicy: string;
  readonly verificationStatus: string;
  readonly warningSummaries: readonly string[];
  readonly warningSummariesTruncated: boolean;
  readonly warningSummaryCount: number;
  readonly workloadIds: readonly string[];
}

export interface SbomAttachmentsPageData {
  readonly attachments: readonly SbomAttachmentDetailRow[];
  readonly count: number;
  readonly limit: number;
  readonly missingEvidence: readonly string[];
  readonly nextAfterAttachmentId: string | null;
  readonly truncated: boolean;
}

export interface SbomComponentCatalogRow {
  readonly componentId: string;
  readonly componentKey: string;
  readonly componentType: string;
  readonly cpe: string;
  readonly dependencyScope: string;
  readonly documentId: string;
  readonly ecosystem: string;
  readonly factId: string;
  readonly licenses: readonly string[];
  readonly observedAt: string;
  readonly packageId: string;
  readonly packageName: string;
  readonly purl: string;
  readonly repositoryIds: readonly string[];
  readonly scopeId: string;
  readonly subjectDigest: string;
  readonly supplierName: string;
  readonly version: string;
  readonly workloadIds: readonly string[];
}

export interface SbomComponentsPageData {
  readonly components: readonly SbomComponentCatalogRow[];
  readonly count: number;
  readonly limit: number;
  readonly nextCursor: string | null;
  readonly truncated: boolean;
}

export interface SbomAttachmentCountWire {
  readonly by_artifact_kind?: unknown;
  readonly by_attachment_status?: unknown;
  readonly missing_evidence?: unknown;
  readonly scope?: unknown;
  readonly total_attachments?: unknown;
}

export interface SbomAttachmentInventoryWire {
  readonly buckets?: readonly Record<string, unknown>[];
  readonly count?: unknown;
  readonly group_by?: unknown;
  readonly limit?: unknown;
  readonly next_offset?: unknown;
  readonly offset?: unknown;
  readonly scope?: unknown;
  readonly truncated?: unknown;
}

export interface SbomAttachmentsListWire {
  readonly attachments?: readonly Record<string, unknown>[];
  readonly count?: unknown;
  readonly limit?: unknown;
  readonly missing_evidence?: unknown;
  readonly next_cursor?: unknown;
  readonly truncated?: unknown;
}

export interface SbomComponentsListWire {
  readonly components?: readonly Record<string, unknown>[];
  readonly count?: unknown;
  readonly limit?: unknown;
  readonly next_cursor?: unknown;
  readonly truncated?: unknown;
}
