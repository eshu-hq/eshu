// api/changedSinceNormalize.ts
// Wire response shapes and normalizers for /api/v0/freshness/* changed-since
// and generation lifecycle endpoints (#12821).

import {
  GENERATION_LIFECYCLE_MAX_OFFSET,
  type ChangeClassification,
  type ChangeCounts,
  type ChangedSinceCategory,
  type ChangedSinceMode,
  type ChangedSincePageData,
  type ChangedSincePaginationMeta,
  type ChangeSample,
  type ChangeSamples,
  type ChangeTruncation,
  type GenerationLifecyclePage,
  type GenerationLifecycleRow,
} from "./changedSince";
import type { EshuTruth } from "./envelope";

export interface WirePaginationMetadata {
  readonly current_page?: number;
  readonly has_more?: boolean;
  readonly limit?: number;
  readonly mode?: string;
  readonly next_args?: Readonly<Record<string, unknown>>;
  readonly returned?: number;
  readonly total_count?: number;
  readonly total_count_accuracy?: string;
  readonly total_pages?: number;
}

export interface WireChangedSinceResponse {
  readonly categories?: readonly WireChangedSinceCategory[];
  readonly current_active_generation_id?: string;
  readonly current_is_delta?: boolean;
  readonly current_observed_at?: string;
  readonly next_offset?: number;
  readonly offset?: number;
  readonly pagination?: WirePaginationMetadata;
  readonly repository?: string;
  readonly sample_limit?: number;
  readonly scope_id?: string;
  readonly scope_kind?: string;
  readonly service_id?: string;
  readonly since_generation_id?: string;
  readonly since_is_delta?: boolean;
  readonly since_observed_at?: string;
  readonly unattributed?: boolean;
  readonly unavailable?: boolean;
  readonly unavailable_reason?: string;
}

interface WireChangedSinceCategory {
  readonly category?: string;
  readonly counts?: Partial<Record<ChangeClassification, number>>;
  readonly samples?: Partial<Record<ChangeClassification, readonly WireChangeSample[]>>;
  readonly truncated?: Partial<Record<ChangeClassification, boolean>>;
  readonly unavailable?: boolean;
}

interface WireChangeSample {
  readonly fact_kind?: string;
  readonly stable_fact_key?: string;
}

export interface WireGenerationLifecycleResponse {
  readonly count?: number;
  readonly generations?: readonly WireGenerationLifecycleRow[];
  readonly limit?: number;
  readonly next_offset?: number;
  readonly offset?: number;
  readonly pagination?: WirePaginationMetadata;
  readonly truncated?: boolean;
}

interface WireGenerationLifecycleRow {
  readonly activated_at?: string;
  readonly collector_kind?: string;
  readonly current_active_generation_id?: string;
  readonly freshness_hint?: string;
  readonly generation_id?: string;
  readonly ingested_at?: string;
  readonly is_active?: boolean;
  readonly latest_failure?: WireGenerationLifecycleFailure | null;
  readonly observed_at?: string;
  readonly queue_status?: Partial<
    Record<
      "dead_letter" | "failed" | "in_flight" | "outstanding" | "retrying" | "succeeded" | "total",
      number
    >
  >;
  readonly scope_id?: string;
  readonly scope_kind?: string;
  readonly source_system?: string;
  readonly status?: string;
  readonly superseded_at?: string;
  readonly trigger_kind?: string;
}

interface WireGenerationLifecycleFailure {
  readonly failure_class?: string;
  readonly failure_message?: string;
  readonly observed_at?: string;
  readonly work_item_status?: string;
}

const classifications: readonly ChangeClassification[] = [
  "added",
  "updated",
  "unchanged",
  "retired",
  "superseded",
];

export function normalizeChangedSince(
  data: WireChangedSinceResponse,
  truth: EshuTruth,
  mode: ChangedSinceMode,
): ChangedSincePageData {
  const categories = (data.categories ?? []).map(normalizeCategory);
  const offset = numberOrZero(data.offset);
  const pagination = normalizePagination(data.pagination);
  const anyCategoryTruncated = categories.some((category) =>
    classifications.some((classification) => category.truncated[classification]),
  );
  const nextOffset = resolveNextOffset(data.next_offset, pagination?.nextOffset ?? null, null);
  const hasMore =
    (pagination?.hasMore ?? (anyCategoryTruncated || nextOffset !== null)) && nextOffset !== null;

  return {
    categories,
    changedCount: categories.reduce((sum, category) => sum + category.changedCount, 0),
    currentActiveGenerationId: str(data.current_active_generation_id),
    currentIsDelta: data.current_is_delta === true,
    currentObservedAt: strOrNull(data.current_observed_at),
    hasMore,
    mode,
    nextOffset,
    offset,
    pagination,
    sampleLimit: numberOrZero(data.sample_limit),
    scopeId: str(data.scope_id),
    scopeKind: mode === "service" ? "service" : str(data.scope_kind),
    scopeLabel: scopeLabel(data, mode),
    sinceGenerationId: str(data.since_generation_id),
    sinceIsDelta: data.since_is_delta === true,
    sinceObservedAt: strOrNull(data.since_observed_at),
    truncated: anyCategoryTruncated || hasMore,
    truth,
    unattributed: data.unattributed === true,
    unchangedCount: categories.reduce((sum, category) => sum + category.counts.unchanged, 0),
    unavailable: data.unavailable === true,
    unavailableReason: str(data.unavailable_reason),
  };
}

export function normalizeGenerationLifecyclePage(
  data: WireGenerationLifecycleResponse,
  truth: EshuTruth,
): GenerationLifecyclePage {
  const generations = (data.generations ?? []).map(normalizeGeneration);
  const offset = numberOrZero(data.offset);
  const truncated = data.truncated === true;
  const pagination = normalizePagination(data.pagination);
  const nextOffset = resolveNextOffset(
    data.next_offset,
    pagination?.nextOffset ?? null,
    truncated &&
      generations.length > 0 &&
      offset + generations.length <= GENERATION_LIFECYCLE_MAX_OFFSET
      ? offset + generations.length
      : null,
  );
  const hasMore = (pagination?.hasMore ?? truncated) && nextOffset !== null;
  return {
    count: numberOrZero(data.count),
    generations,
    hasMore,
    limit: numberOrZero(data.limit),
    nextOffset,
    offset,
    pagination,
    truncated,
    truth,
  };
}

function normalizePagination(
  meta: WirePaginationMetadata | undefined,
): ChangedSincePaginationMeta | null {
  if (!meta) return null;
  const rawNextOffset = meta.next_args?.offset;
  const nextOffset =
    typeof rawNextOffset === "number" && Number.isFinite(rawNextOffset)
      ? Math.max(0, Math.trunc(rawNextOffset))
      : null;
  return {
    currentPage: numberOrZero(meta.current_page),
    hasMore: meta.has_more === true,
    limit: numberOrZero(meta.limit),
    mode: str(meta.mode) || "offset",
    nextOffset,
    returned: numberOrZero(meta.returned),
    totalCount: numberOrZero(meta.total_count),
    totalCountAccuracy: str(meta.total_count_accuracy) || "exact",
    totalPages: numberOrZero(meta.total_pages),
  };
}

function resolveNextOffset(
  wireNextOffset: number | undefined,
  metaNextOffset: number | null,
  fallbackNextOffset: number | null,
): number | null {
  if (typeof wireNextOffset === "number" && Number.isFinite(wireNextOffset)) {
    return Math.max(0, Math.trunc(wireNextOffset));
  }
  if (metaNextOffset !== null) return metaNextOffset;
  return fallbackNextOffset;
}

function normalizeCategory(category: WireChangedSinceCategory): ChangedSinceCategory {
  const counts = normalizeCounts(category.counts);
  return {
    category: str(category.category),
    changedCount: counts.added + counts.updated + counts.retired + counts.superseded,
    counts,
    samples: normalizeSamples(category.samples),
    truncated: normalizeTruncated(category.truncated),
    unavailable: category.unavailable === true,
  };
}

function normalizeCounts(counts: WireChangedSinceCategory["counts"]): ChangeCounts {
  return {
    added: numberOrZero(counts?.added),
    retired: numberOrZero(counts?.retired),
    superseded: numberOrZero(counts?.superseded),
    unchanged: numberOrZero(counts?.unchanged),
    updated: numberOrZero(counts?.updated),
  };
}

function normalizeSamples(samples: WireChangedSinceCategory["samples"]): ChangeSamples {
  return classifications.reduce(
    (acc, classification) => {
      acc[classification] = (samples?.[classification] ?? []).map(normalizeSample);
      return acc;
    },
    {} as Record<ChangeClassification, readonly ChangeSample[]>,
  );
}

function normalizeSample(sample: WireChangeSample): ChangeSample {
  return {
    factKind: str(sample.fact_kind),
    stableFactKey: str(sample.stable_fact_key),
  };
}

function normalizeTruncated(truncated: WireChangedSinceCategory["truncated"]): ChangeTruncation {
  return Object.fromEntries(
    classifications.map((classification) => [classification, truncated?.[classification] === true]),
  ) as ChangeTruncation;
}

function normalizeGeneration(row: WireGenerationLifecycleRow): GenerationLifecycleRow {
  const queue = row.queue_status ?? {};
  return {
    activatedAt: strOrNull(row.activated_at),
    collectorKind: str(row.collector_kind),
    currentActiveGenerationId: str(row.current_active_generation_id),
    freshnessHint: str(row.freshness_hint),
    generationId: str(row.generation_id),
    ingestedAt: strOrNull(row.ingested_at),
    isActive: row.is_active === true,
    latestFailure: generationFailureMessage(row.latest_failure),
    observedAt: strOrNull(row.observed_at),
    queueDeadLetter: numberOrZero(queue.dead_letter),
    queueFailed: numberOrZero(queue.failed),
    queueInFlight: numberOrZero(queue.in_flight),
    queueOutstanding: numberOrZero(queue.outstanding),
    queueRetrying: numberOrZero(queue.retrying),
    queueSucceeded: numberOrZero(queue.succeeded),
    queueTotal: numberOrZero(queue.total),
    scopeId: str(row.scope_id),
    scopeKind: str(row.scope_kind),
    sourceSystem: str(row.source_system),
    status: str(row.status),
    supersededAt: strOrNull(row.superseded_at),
    triggerKind: str(row.trigger_kind),
  };
}

function generationFailureMessage(
  failure: WireGenerationLifecycleFailure | null | undefined,
): string {
  if (!failure) return "";
  return str(failure.failure_message) || str(failure.failure_class);
}

function scopeLabel(data: WireChangedSinceResponse, mode: ChangedSinceMode): string {
  if (mode === "service") return str(data.service_id);
  return str(data.repository) || str(data.scope_id);
}

function str(value: string | undefined): string {
  return value?.trim() ?? "";
}

function strOrNull(value: string | undefined): string | null {
  const trimmed = str(value);
  return trimmed.length > 0 ? trimmed : null;
}

function numberOrZero(value: number | undefined): number {
  return typeof value === "number" && Number.isFinite(value) ? value : 0;
}
