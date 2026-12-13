// api/imageWorkbench.ts
// Single-endpoint AbortSignal-aware loaders for all 5 Go container-image routes:
//   - GET /api/v0/images
//   - GET /api/v0/images/tag-history
//   - GET /api/v0/supply-chain/container-images/identities/count
//   - GET /api/v0/supply-chain/container-images/identities/inventory
//   - GET /api/v0/supply-chain/container-images/identities

import type { EshuApiClient, EshuApiRequestOptions } from "./client";
import { EshuEnvelopeError } from "./envelope";
import {
  clampInt,
  extractImageWorkbenchError,
  isCallerAbort,
  nonEmpty,
  normalizeIdentitiesList,
  normalizeIdentityCount,
  normalizeIdentityInventory,
  normalizeImagesList,
  normalizeTagHistory,
} from "./imageWorkbenchNormalize";
import type {
  IdentitiesListWire,
  IdentityCountWire,
  IdentityInventoryWire,
  ImageIdentitiesListQuery,
  ImageIdentitiesPageData,
  ImageIdentityAggregateQuery,
  ImageIdentityCountData,
  ImageIdentityGroupBy,
  ImageIdentityInventoryBucket,
  ImageIdentityInventoryData,
  ImageIdentityInventoryQuery,
  ImageIdentityOutcome,
  ImageIdentityRow,
  ImageIdentitySourceBridge,
  ImageSectionPage,
  ImagesListPageData,
  ImagesListQuery,
  ImagesListWire,
  ImageTagHistoryPageData,
  ImageTagHistoryQuery,
  ImageTagHistoryRow,
  TagHistoryWire,
} from "./imageWorkbenchTypes";

export type {
  ImageIdentitiesListQuery,
  ImageIdentitiesPageData,
  ImageIdentityAggregateQuery,
  ImageIdentityCountData,
  ImageIdentityGroupBy,
  ImageIdentityInventoryBucket,
  ImageIdentityInventoryData,
  ImageIdentityInventoryQuery,
  ImageIdentityOutcome,
  ImageIdentityRow,
  ImageIdentitySourceBridge,
  ImageSectionPage,
  ImagesListPageData,
  ImagesListQuery,
  ImageTagHistoryPageData,
  ImageTagHistoryQuery,
  ImageTagHistoryRow,
};

export const imageWorkbenchPaths = {
  identities: "/api/v0/supply-chain/container-images/identities",
  identitiesCount: "/api/v0/supply-chain/container-images/identities/count",
  identitiesInventory: "/api/v0/supply-chain/container-images/identities/inventory",
  images: "/api/v0/images",
  tagHistory: "/api/v0/images/tag-history",
} as const;

function appendParam(params: URLSearchParams, key: string, value: string | undefined): void {
  const trimmed = nonEmpty(value);
  if (trimmed !== "") params.set(key, trimmed);
}

function appendIdentityScopeParams(
  params: URLSearchParams,
  query: ImageIdentityAggregateQuery,
): void {
  appendParam(params, "digest", query.digest);
  appendParam(params, "image_ref", query.imageRef);
  appendParam(params, "source_repository_id", query.sourceRepositoryId);
  appendParam(params, "repository_id", query.repositoryId);
  appendParam(params, "outcome", query.outcome);
}

async function fetchSingle<TWire, TData>(
  client: EshuApiClient,
  path: string,
  normalize: (wire: TWire) => TData,
  fallbackError: string,
  options?: EshuApiRequestOptions,
): Promise<ImageSectionPage<TData>> {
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
    throw new Error(extractImageWorkbenchError(err, fallbackError));
  }
}

export async function loadImagesPage(
  client: EshuApiClient,
  query: ImagesListQuery = {},
  options?: EshuApiRequestOptions,
): Promise<ImageSectionPage<ImagesListPageData>> {
  const params = new URLSearchParams();
  params.set("limit", String(clampInt(query.limit, 50, 1, 200)));
  params.set("offset", String(clampInt(query.offset, 0, 0, 1000000)));
  appendParam(params, "digest", query.digest);
  appendParam(params, "repository_id", query.repositoryId);
  appendParam(params, "tag", query.tag);
  return fetchSingle<ImagesListWire, ImagesListPageData>(
    client,
    `${imageWorkbenchPaths.images}?${params.toString()}`,
    normalizeImagesList,
    "failed to load container image inventory",
    options,
  );
}

export async function loadImageTagHistoryPage(
  client: EshuApiClient,
  query: ImageTagHistoryQuery,
  options?: EshuApiRequestOptions,
): Promise<ImageSectionPage<ImageTagHistoryPageData>> {
  const params = new URLSearchParams();
  appendParam(params, "repository_id", query.repositoryId);
  appendParam(params, "tag", query.tag);
  params.set("limit", String(clampInt(query.limit, 50, 1, 200)));
  appendParam(params, "cursor", query.cursor);
  return fetchSingle<TagHistoryWire, ImageTagHistoryPageData>(
    client,
    `${imageWorkbenchPaths.tagHistory}?${params.toString()}`,
    normalizeTagHistory,
    "failed to load container image tag history",
    options,
  );
}

export async function loadImageIdentityCount(
  client: EshuApiClient,
  query: ImageIdentityAggregateQuery = {},
  options?: EshuApiRequestOptions,
): Promise<ImageSectionPage<ImageIdentityCountData>> {
  const params = new URLSearchParams();
  appendIdentityScopeParams(params, query);
  const qs = params.toString();
  const path = qs
    ? `${imageWorkbenchPaths.identitiesCount}?${qs}`
    : imageWorkbenchPaths.identitiesCount;
  return fetchSingle<IdentityCountWire, ImageIdentityCountData>(
    client,
    path,
    normalizeIdentityCount,
    "failed to load container image identity counts",
    options,
  );
}

export async function loadImageIdentityInventoryPage(
  client: EshuApiClient,
  query: ImageIdentityInventoryQuery = {},
  options?: EshuApiRequestOptions,
): Promise<ImageSectionPage<ImageIdentityInventoryData>> {
  const params = new URLSearchParams();
  params.set("group_by", query.groupBy ?? "outcome");
  params.set("limit", String(clampInt(query.limit, 25, 1, 500)));
  params.set("offset", String(clampInt(query.offset, 0, 0, 10000)));
  appendIdentityScopeParams(params, query);
  return fetchSingle<IdentityInventoryWire, ImageIdentityInventoryData>(
    client,
    `${imageWorkbenchPaths.identitiesInventory}?${params.toString()}`,
    normalizeIdentityInventory,
    "failed to load container image identity inventory",
    options,
  );
}

export async function loadImageIdentitiesPage(
  client: EshuApiClient,
  query: ImageIdentitiesListQuery,
  options?: EshuApiRequestOptions,
): Promise<ImageSectionPage<ImageIdentitiesPageData>> {
  const params = new URLSearchParams();
  params.set("limit", String(clampInt(query.limit, 25, 1, 200)));
  appendIdentityScopeParams(params, query);
  appendParam(params, "after_identity_id", query.afterIdentityId);
  return fetchSingle<IdentitiesListWire, ImageIdentitiesPageData>(
    client,
    `${imageWorkbenchPaths.identities}?${params.toString()}`,
    normalizeIdentitiesList,
    "failed to load container image identities",
    options,
  );
}
