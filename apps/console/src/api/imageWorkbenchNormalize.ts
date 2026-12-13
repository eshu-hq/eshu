// api/imageWorkbenchNormalize.ts
// Wire decoders and error/abort helpers for the Container Images & Identities
// Workbench API adapters.

import { imageRowsFromResponse } from "./imageInventory";
import type {
  IdentitiesListWire,
  IdentityCountWire,
  IdentityInventoryWire,
  IdentityRowWire,
  ImageIdentitiesPageData,
  ImageIdentityCountData,
  ImageIdentityGroupBy,
  ImageIdentityInventoryData,
  ImageIdentityRow,
  ImageIdentitySourceBridge,
  ImagesListPageData,
  ImagesListWire,
  ImageTagHistoryPageData,
  ImageTagHistoryRow,
  SourceBridgeWire,
  TagHistoryRowWire,
  TagHistoryWire,
} from "./imageWorkbenchTypes";

export function nonEmpty(value: string | undefined): string {
  return (value ?? "").trim();
}

export function clampInt(
  raw: number | undefined,
  fallback: number,
  min: number,
  max: number,
): number {
  if (raw === undefined || !Number.isFinite(raw)) return fallback;
  return Math.max(min, Math.min(max, Math.trunc(raw)));
}

export function isCallerAbort(err: unknown, signal?: AbortSignal): boolean {
  if (signal?.aborted) {
    if (err instanceof Error && err.name === "TimeoutError") return false;
    if (typeof err === "object" && err !== null && "name" in err && err.name === "TimeoutError") {
      return false;
    }
    return true;
  }
  return (
    typeof err === "object" &&
    err !== null &&
    "name" in err &&
    (err as { readonly name?: unknown }).name === "AbortError"
  );
}

export function extractImageWorkbenchError(err: unknown, fallback: string): string {
  if (err instanceof Error && err.message.trim() !== "") return err.message.trim();
  if (
    typeof err === "object" &&
    err !== null &&
    "message" in err &&
    typeof (err as { readonly message?: unknown }).message === "string"
  ) {
    const msg = (err as { readonly message: string }).message.trim();
    if (msg !== "") return msg;
  }
  return fallback;
}

function asStrings(values: readonly unknown[] | undefined): readonly string[] {
  if (!Array.isArray(values)) return [];
  return values.filter((v): v is string => typeof v === "string" && v.trim() !== "");
}

function asCountMap(raw: Readonly<Record<string, unknown>> | undefined): Record<string, number> {
  if (!raw || typeof raw !== "object") return {};
  const out: Record<string, number> = {};
  for (const [k, v] of Object.entries(raw)) {
    if (typeof v === "number" && Number.isFinite(v)) out[k] = v;
  }
  return out;
}

function asStringMap(raw: Readonly<Record<string, unknown>> | undefined): Record<string, string> {
  if (!raw || typeof raw !== "object") return {};
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(raw)) {
    if (typeof v === "string" && v.trim() !== "") out[k] = v.trim();
  }
  return out;
}

function normalizeSourceBridge(
  wire: SourceBridgeWire | undefined,
): ImageIdentitySourceBridge | null {
  if (!wire || typeof wire !== "object") return null;
  const sourceRepositoryId = nonEmpty(wire.source_repository_id);
  if (!sourceRepositoryId) return null;
  return {
    sourceRepositoryId,
    imageRepositoryIds: asStrings(wire.image_repository_ids),
    missingEvidence: asStrings(wire.missing_evidence),
    warnings: asStrings(wire.warnings),
  };
}

export function normalizeImagesList(wire: ImagesListWire): ImagesListPageData {
  const images = imageRowsFromResponse(wire);
  const truncated = wire.truncated === true;
  const nextOffset =
    truncated &&
    typeof wire.next_cursor?.offset === "number" &&
    Number.isFinite(wire.next_cursor.offset)
      ? wire.next_cursor.offset
      : null;
  return {
    images,
    count: typeof wire.count === "number" ? wire.count : images.length,
    limit: typeof wire.limit === "number" ? wire.limit : 50,
    offset: typeof wire.offset === "number" ? wire.offset : 0,
    truncated,
    nextOffset,
  };
}

function normalizeTagHistoryRow(wire: TagHistoryRowWire): ImageTagHistoryRow {
  return {
    tag: nonEmpty(wire.tag),
    resolvedDigest: nonEmpty(wire.resolved_digest),
    previousDigest: nonEmpty(wire.previous_digest),
    mutated: wire.mutated === true,
    firstObservedAt: nonEmpty(wire.first_observed_at),
    repositoryId: nonEmpty(wire.repository_id),
    identityStrength: nonEmpty(wire.identity_strength),
  };
}

export function normalizeTagHistory(wire: TagHistoryWire): ImageTagHistoryPageData {
  const history = Array.isArray(wire.tag_history)
    ? wire.tag_history.map(normalizeTagHistoryRow)
    : [];
  const truncated = wire.truncated === true;
  const nextCursor =
    truncated && nonEmpty(wire.next_cursor) !== "" ? nonEmpty(wire.next_cursor) : null;
  return {
    history,
    count: typeof wire.count === "number" ? wire.count : history.length,
    limit: typeof wire.limit === "number" ? wire.limit : 50,
    truncated,
    imageRef: nonEmpty(wire.image_ref),
    repositoryId: nonEmpty(wire.repository_id),
    tag: nonEmpty(wire.tag),
    grantFiltered: wire.grant_filtered === true,
    nextCursor,
  };
}

export function normalizeIdentityCount(wire: IdentityCountWire): ImageIdentityCountData {
  return {
    totalIdentities: typeof wire.total_identities === "number" ? wire.total_identities : 0,
    byOutcome: asCountMap(wire.by_outcome),
    byIdentityStrength: asCountMap(wire.by_identity_strength),
    scope: asStringMap(wire.scope),
    sourceBridge: normalizeSourceBridge(wire.source_bridge),
  };
}

function parseGroupBy(raw: string | undefined): ImageIdentityGroupBy {
  if (raw === "identity_strength" || raw === "repository_id") return raw;
  return "outcome";
}

export function normalizeIdentityInventory(
  wire: IdentityInventoryWire,
): ImageIdentityInventoryData {
  const buckets = (wire.buckets ?? []).map((b) => ({
    dimension: nonEmpty(b.dimension),
    value: nonEmpty(b.value),
    count: typeof b.count === "number" && Number.isFinite(b.count) ? b.count : 0,
  }));
  const truncated = wire.truncated === true;
  const nextOffset =
    truncated && typeof wire.next_offset === "number" && Number.isFinite(wire.next_offset)
      ? wire.next_offset
      : null;
  return {
    buckets,
    count: typeof wire.count === "number" ? wire.count : buckets.length,
    limit: typeof wire.limit === "number" ? wire.limit : 100,
    offset: typeof wire.offset === "number" ? wire.offset : 0,
    groupBy: parseGroupBy(wire.group_by),
    truncated,
    nextOffset,
    scope: asStringMap(wire.scope),
  };
}

function normalizeIdentityRow(wire: IdentityRowWire): ImageIdentityRow {
  return {
    identityId: nonEmpty(wire.identity_id),
    digest: nonEmpty(wire.digest),
    imageRef: nonEmpty(wire.image_ref),
    repositoryId: nonEmpty(wire.repository_id),
    sourceRepositoryIds: asStrings(wire.source_repository_ids),
    sourceRevision: nonEmpty(wire.source_revision),
    sourceRevisionProvenance: nonEmpty(wire.source_revision_provenance),
    workloadIds: asStrings(wire.workload_ids),
    serviceIds: asStrings(wire.service_ids),
    outcome: nonEmpty(wire.outcome),
    reason: nonEmpty(wire.reason),
    identityStrength: nonEmpty(wire.identity_strength),
    canonicalId: nonEmpty(wire.canonical_id),
    canonicalWrites:
      typeof wire.canonical_writes === "number" && Number.isFinite(wire.canonical_writes)
        ? wire.canonical_writes
        : 0,
    sourceLayers: asStrings(wire.source_layers),
    evidenceFactIds: asStrings(wire.evidence_fact_ids),
    missingEvidence: asStrings(wire.missing_evidence),
    sourceFreshness: nonEmpty(wire.source_freshness),
    sourceConfidence: nonEmpty(wire.source_confidence),
  };
}

export function normalizeIdentitiesList(wire: IdentitiesListWire): ImageIdentitiesPageData {
  const identities = Array.isArray(wire.identities)
    ? wire.identities.map(normalizeIdentityRow).filter((r) => r.identityId !== "")
    : [];
  const truncated = wire.truncated === true;
  const cursor = nonEmpty(wire.next_cursor?.after_identity_id);
  return {
    identities,
    count: typeof wire.count === "number" ? wire.count : identities.length,
    limit: typeof wire.limit === "number" ? wire.limit : 50,
    truncated,
    nextCursor: truncated && cursor !== "" ? cursor : null,
    sourceBridge: normalizeSourceBridge(wire.source_bridge),
  };
}
