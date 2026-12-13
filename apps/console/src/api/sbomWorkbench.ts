// api/sbomWorkbench.ts
// Single-endpoint AbortSignal-aware loaders for all 4 Go supply-chain SBOM routes:
//   - GET /api/v0/supply-chain/sbom-attestations/attachments/count
//   - GET /api/v0/supply-chain/sbom-attestations/attachments/inventory
//   - GET /api/v0/supply-chain/sbom-attestations/attachments
//   - GET /api/v0/supply-chain/sbom-components

import type { EshuApiClient, EshuApiRequestOptions } from "./client";
import { EshuEnvelopeError } from "./envelope";
import {
  clampInt,
  extractSbomWorkbenchError,
  isCallerAbort,
  nonEmpty,
  normalizeSbomAttachmentCount,
  normalizeSbomAttachmentInventory,
  normalizeSbomAttachmentsList,
  normalizeSbomComponentsList,
} from "./sbomWorkbenchNormalize";
import type {
  SbomArtifactKind,
  SbomAttachmentCountData,
  SbomAttachmentCountWire,
  SbomAttachmentDetailRow,
  SbomAttachmentInventoryData,
  SbomAttachmentInventoryQuery,
  SbomAttachmentInventoryWire,
  SbomAttachmentScopeQuery,
  SbomAttachmentsListQuery,
  SbomAttachmentsListWire,
  SbomAttachmentsPageData,
  SbomAttachmentStatus,
  SbomComponentCatalogRow,
  SbomComponentEvidenceItem,
  SbomComponentsListQuery,
  SbomComponentsListWire,
  SbomComponentsPageData,
  SbomDependencyRelationshipItem,
  SbomExternalReferenceItem,
  SbomInventoryBucket,
  SbomInventoryDimension,
  SbomSectionPage,
  SbomSlsaMaterialItem,
  SbomSlsaProvenance,
} from "./sbomWorkbenchTypes";

export {
  SBOM_ARTIFACT_KINDS,
  SBOM_ATTACHMENT_STATUSES,
  SBOM_INVENTORY_DIMENSIONS,
} from "./sbomWorkbenchTypes";

export type {
  SbomArtifactKind,
  SbomAttachmentCountData,
  SbomAttachmentDetailRow,
  SbomAttachmentInventoryData,
  SbomAttachmentInventoryQuery,
  SbomAttachmentScopeQuery,
  SbomAttachmentsListQuery,
  SbomAttachmentsPageData,
  SbomAttachmentStatus,
  SbomComponentCatalogRow,
  SbomComponentEvidenceItem,
  SbomComponentsListQuery,
  SbomComponentsPageData,
  SbomDependencyRelationshipItem,
  SbomExternalReferenceItem,
  SbomInventoryBucket,
  SbomInventoryDimension,
  SbomSectionPage,
  SbomSlsaMaterialItem,
  SbomSlsaProvenance,
};

export const sbomWorkbenchPaths = {
  attachments: "/api/v0/supply-chain/sbom-attestations/attachments",
  attachmentsCount: "/api/v0/supply-chain/sbom-attestations/attachments/count",
  attachmentsInventory: "/api/v0/supply-chain/sbom-attestations/attachments/inventory",
  components: "/api/v0/supply-chain/sbom-components",
} as const;

function appendParam(params: URLSearchParams, key: string, value: string | undefined): void {
  const trimmed = nonEmpty(value);
  if (trimmed !== "") params.set(key, trimmed);
}

function appendAttachmentScopeParams(
  params: URLSearchParams,
  query: SbomAttachmentScopeQuery,
): void {
  appendParam(params, "subject_digest", query.subjectDigest);
  appendParam(params, "document_id", query.documentId);
  appendParam(params, "document_digest", query.documentDigest);
  appendParam(params, "repository_id", query.repositoryId);
  appendParam(params, "workload_id", query.workloadId);
  appendParam(params, "service_id", query.serviceId);
  appendParam(params, "attachment_status", query.attachmentStatus);
  appendParam(params, "artifact_kind", query.artifactKind);
}

async function fetchSingle<TWire, TData>(
  client: EshuApiClient,
  path: string,
  normalize: (wire: TWire) => TData,
  fallbackError: string,
  options?: EshuApiRequestOptions,
): Promise<SbomSectionPage<TData>> {
  try {
    const envelope =
      options?.signal !== undefined
        ? await client.get<TWire>(path, { signal: options.signal })
        : await client.get<TWire>(path);
    if (envelope.error !== null) throw new EshuEnvelopeError(envelope.error);
    if (envelope.data === null) throw new Error("Eshu envelope success response is missing data");
    return { data: normalize(envelope.data), truth: envelope.truth ?? null };
  } catch (err: unknown) {
    if (isCallerAbort(err, options?.signal)) throw err;
    throw new Error(extractSbomWorkbenchError(err, fallbackError));
  }
}

export async function loadSbomAttachmentCount(
  client: EshuApiClient,
  query: SbomAttachmentScopeQuery = {},
  options?: EshuApiRequestOptions,
): Promise<SbomSectionPage<SbomAttachmentCountData>> {
  const params = new URLSearchParams();
  appendAttachmentScopeParams(params, query);
  const qs = params.toString();
  const path = qs
    ? `${sbomWorkbenchPaths.attachmentsCount}?${qs}`
    : sbomWorkbenchPaths.attachmentsCount;
  return fetchSingle<SbomAttachmentCountWire, SbomAttachmentCountData>(
    client,
    path,
    normalizeSbomAttachmentCount,
    "failed to load SBOM attachment counts",
    options,
  );
}

export async function loadSbomAttachmentInventory(
  client: EshuApiClient,
  query: SbomAttachmentInventoryQuery = {},
  options?: EshuApiRequestOptions,
): Promise<SbomSectionPage<SbomAttachmentInventoryData>> {
  const params = new URLSearchParams();
  params.set("group_by", query.groupBy ?? "subject_digest");
  params.set("limit", String(clampInt(query.limit, 50, 1, 500)));
  params.set("offset", String(clampInt(query.offset, 0, 0, 10000)));
  appendAttachmentScopeParams(params, query);
  return fetchSingle<SbomAttachmentInventoryWire, SbomAttachmentInventoryData>(
    client,
    `${sbomWorkbenchPaths.attachmentsInventory}?${params.toString()}`,
    normalizeSbomAttachmentInventory,
    "failed to load SBOM attachment inventory",
    options,
  );
}

export async function loadSbomAttachmentsPage(
  client: EshuApiClient,
  query: SbomAttachmentsListQuery,
  options?: EshuApiRequestOptions,
): Promise<SbomSectionPage<SbomAttachmentsPageData>> {
  const params = new URLSearchParams();
  appendAttachmentScopeParams(params, query);
  params.set("limit", String(clampInt(query.limit, 25, 1, 200)));
  appendParam(params, "after_attachment_id", query.afterAttachmentId);
  return fetchSingle<SbomAttachmentsListWire, SbomAttachmentsPageData>(
    client,
    `${sbomWorkbenchPaths.attachments}?${params.toString()}`,
    normalizeSbomAttachmentsList,
    "failed to load SBOM attachments",
    options,
  );
}

export async function loadSbomComponentsPage(
  client: EshuApiClient,
  query: SbomComponentsListQuery = {},
  options?: EshuApiRequestOptions,
): Promise<SbomSectionPage<SbomComponentsPageData>> {
  const params = new URLSearchParams();
  params.set("limit", String(clampInt(query.limit, 50, 1, 200)));
  appendParam(params, "purl", query.purl);
  appendParam(params, "ecosystem", query.ecosystem);
  appendParam(params, "package_name", query.packageName);
  appendParam(params, "version", query.version);
  appendParam(params, "subject_digest", query.subjectDigest);
  appendParam(params, "license", query.license);
  appendParam(params, "repository_id", query.repositoryId);
  appendParam(params, "workload_id", query.workloadId);
  appendParam(params, "scope_id", query.scopeId);
  appendParam(params, "cursor", query.cursor);
  return fetchSingle<SbomComponentsListWire, SbomComponentsPageData>(
    client,
    `${sbomWorkbenchPaths.components}?${params.toString()}`,
    normalizeSbomComponentsList,
    "failed to load SBOM components",
    options,
  );
}
