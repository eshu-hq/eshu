import {
  normalizeChangedSince,
  normalizeGenerationLifecyclePage,
  type WireChangedSinceResponse,
  type WireGenerationLifecycleResponse,
} from "./changedSinceNormalize";
import type { EshuApiClient } from "./client";
import { EshuEnvelopeError, unwrapEnvelope, type EshuTruth } from "./envelope";

export type ChangedSinceMode = "repository" | "service";
export type ChangeClassification = "added" | "updated" | "unchanged" | "retired" | "superseded";

export const CHANGED_SINCE_DEFAULT_SAMPLE_LIMIT = 25;
export const CHANGED_SINCE_MAX_SAMPLE_LIMIT = 200;
export const CHANGED_SINCE_MAX_OFFSET = 10_000;
export const GENERATION_LIFECYCLE_DEFAULT_LIMIT = 10;
export const GENERATION_LIFECYCLE_MAX_LIMIT = 500;
export const GENERATION_LIFECYCLE_MAX_OFFSET = 10_000;

export interface ChangedSincePaginationMeta {
  readonly currentPage: number;
  readonly hasMore: boolean;
  readonly limit: number;
  readonly mode: string;
  readonly nextOffset: number | null;
  readonly returned: number;
  readonly totalCount: number;
  readonly totalCountAccuracy: string;
  readonly totalPages: number;
}

export interface ChangeCounts {
  readonly added: number;
  readonly updated: number;
  readonly unchanged: number;
  readonly retired: number;
  readonly superseded: number;
}

export interface ChangeSample {
  readonly factKind: string;
  readonly stableFactKey: string;
}

export type ChangeSamples = Record<ChangeClassification, readonly ChangeSample[]>;
export type ChangeTruncation = Record<ChangeClassification, boolean>;

export interface ChangedSinceCategory {
  readonly category: string;
  readonly changedCount: number;
  readonly counts: ChangeCounts;
  readonly samples: ChangeSamples;
  readonly truncated: ChangeTruncation;
  readonly unavailable: boolean;
}

export interface ChangedSincePageData {
  readonly categories: readonly ChangedSinceCategory[];
  readonly changedCount: number;
  readonly currentActiveGenerationId: string;
  readonly currentIsDelta: boolean;
  readonly currentObservedAt: string | null;
  readonly hasMore: boolean;
  readonly mode: ChangedSinceMode;
  readonly nextOffset: number | null;
  readonly offset: number;
  readonly pagination: ChangedSincePaginationMeta | null;
  readonly sampleLimit: number;
  readonly scopeId: string;
  readonly scopeKind: string;
  readonly scopeLabel: string;
  readonly sinceGenerationId: string;
  readonly sinceIsDelta: boolean;
  readonly sinceObservedAt: string | null;
  readonly truncated: boolean;
  readonly truth: EshuTruth;
  readonly unattributed: boolean;
  readonly unchangedCount: number;
  readonly unavailable: boolean;
  readonly unavailableReason: string;
}

export interface RepositoryChangedSinceQuery {
  readonly offset?: number;
  readonly repository?: string;
  readonly sampleLimit?: number;
  readonly scopeId?: string;
  readonly sinceGenerationId?: string;
  readonly sinceObservedAt?: string;
}

export interface ServiceChangedSinceQuery {
  readonly offset?: number;
  readonly sampleLimit?: number;
  readonly scopeId?: string;
  readonly serviceId: string;
  readonly sinceGenerationId: string;
}

export interface GenerationLifecycleQuery {
  readonly collectorKind?: string;
  readonly generationId?: string;
  readonly limit?: number;
  readonly offset?: number;
  readonly repository?: string;
  readonly scopeId?: string;
  readonly sourceSystem?: string;
  readonly status?: string;
}

export interface ChangedSinceLoadOptions {
  readonly signal?: AbortSignal;
}

export type GenerationLifecycleLoadOptions = ChangedSinceLoadOptions;

export interface GenerationLifecycleRow {
  readonly activatedAt: string | null;
  readonly collectorKind: string;
  readonly currentActiveGenerationId: string;
  readonly freshnessHint: string;
  readonly generationId: string;
  readonly ingestedAt: string | null;
  readonly isActive: boolean;
  readonly latestFailure: string;
  readonly observedAt: string | null;
  readonly queueDeadLetter: number;
  readonly queueFailed: number;
  readonly queueInFlight: number;
  readonly queueOutstanding: number;
  readonly queueRetrying: number;
  readonly queueSucceeded: number;
  readonly queueTotal: number;
  readonly scopeId: string;
  readonly scopeKind: string;
  readonly sourceSystem: string;
  readonly status: string;
  readonly supersededAt: string | null;
  readonly triggerKind: string;
}

export interface GenerationLifecyclePage {
  readonly count: number;
  readonly generations: readonly GenerationLifecycleRow[];
  readonly hasMore: boolean;
  readonly limit: number;
  readonly nextOffset: number | null;
  readonly offset: number;
  readonly pagination: ChangedSincePaginationMeta | null;
  readonly truncated: boolean;
  readonly truth: EshuTruth;
}

export async function loadRepositoryChangedSince(
  client: EshuApiClient,
  query: RepositoryChangedSinceQuery,
  options: ChangedSinceLoadOptions = {},
): Promise<ChangedSincePageData> {
  const path = repositoryChangedSincePath(query);
  const envelope = options.signal
    ? await client.get<WireChangedSinceResponse>(path, { signal: options.signal })
    : await client.get<WireChangedSinceResponse>(path);
  if (envelope.error) throw new EshuEnvelopeError(envelope.error);
  const { data, truth } = unwrapEnvelope(envelope);
  return normalizeChangedSince(data, truth, "repository");
}

export async function loadServiceChangedSince(
  client: EshuApiClient,
  query: ServiceChangedSinceQuery,
  options: ChangedSinceLoadOptions = {},
): Promise<ChangedSincePageData> {
  const path = serviceChangedSincePath(query);
  const envelope = options.signal
    ? await client.get<WireChangedSinceResponse>(path, { signal: options.signal })
    : await client.get<WireChangedSinceResponse>(path);
  if (envelope.error) throw new EshuEnvelopeError(envelope.error);
  const { data, truth } = unwrapEnvelope(envelope);
  return normalizeChangedSince(data, truth, "service");
}

export async function loadGenerationLifecycle(
  client: EshuApiClient,
  query: GenerationLifecycleQuery,
  options: GenerationLifecycleLoadOptions = {},
): Promise<GenerationLifecyclePage> {
  const envelope = await client.get<WireGenerationLifecycleResponse>(
    generationLifecyclePath(query),
    { signal: options.signal },
  );
  if (envelope.error) throw new EshuEnvelopeError(envelope.error);
  const { data, truth } = unwrapEnvelope(envelope);
  return normalizeGenerationLifecyclePage(data, truth);
}

export function repositoryChangedSincePath(query: RepositoryChangedSinceQuery): string {
  if ((query.repository?.trim() ?? "") !== "" && (query.scopeId?.trim() ?? "") !== "") {
    throw new Error("repository and scopeId are mutually exclusive");
  }
  const params = new URLSearchParams();
  addParam(params, "repository", query.repository);
  addParam(params, "scope_id", query.scopeId);
  addParam(params, "since_generation_id", query.sinceGenerationId);
  addParam(params, "since_observed_at", query.sinceObservedAt);
  addNumberParam(params, "sample_limit", query.sampleLimit);
  addPositiveOffsetParam(params, query.offset);
  return `/api/v0/freshness/changed-since?${params.toString()}`;
}

export function serviceChangedSincePath(query: ServiceChangedSinceQuery): string {
  const params = new URLSearchParams();
  addParam(params, "service_id", query.serviceId);
  addParam(params, "scope_id", query.scopeId);
  addParam(params, "since_generation_id", query.sinceGenerationId);
  addNumberParam(params, "sample_limit", query.sampleLimit);
  addPositiveOffsetParam(params, query.offset);
  return `/api/v0/freshness/services/changed-since?${params.toString()}`;
}

export function generationLifecyclePath(query: GenerationLifecycleQuery): string {
  const params = new URLSearchParams();
  addParam(params, "scope_id", query.scopeId);
  addParam(params, "repository", query.repository);
  addParam(params, "collector_kind", query.collectorKind);
  addParam(params, "source_system", query.sourceSystem);
  addParam(params, "generation_id", query.generationId);
  addParam(params, "status", query.status);
  addNumberParam(params, "limit", query.limit);
  addPositiveOffsetParam(params, query.offset);
  return `/api/v0/freshness/generations?${params.toString()}`;
}

function addParam(params: URLSearchParams, name: string, value: string | undefined): void {
  const trimmed = value?.trim() ?? "";
  if (trimmed.length > 0) params.set(name, trimmed);
}

function addNumberParam(params: URLSearchParams, name: string, value: number | undefined): void {
  if (typeof value === "number" && Number.isFinite(value)) params.set(name, String(value));
}

function addPositiveOffsetParam(params: URLSearchParams, offset: number | undefined): void {
  if (typeof offset === "number" && Number.isFinite(offset) && offset > 0) {
    params.set("offset", String(Math.trunc(offset)));
  }
}
