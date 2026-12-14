import type { EshuApiClient, EshuApiRequestOptions } from "./client";
import { EshuEnvelopeError, type TruthLevel } from "./envelope";
import type { FindingRow } from "./eshuConsoleLive";

export const DEAD_CODE_MAX_OFFSET = 2499;
export const DEAD_CODE_INVESTIGATION_MAX_OFFSET = 2000;
export const DEAD_CODE_MAX_LIMIT = 500;

export interface DeadCodeQuery {
  readonly candidateKind?: string;
  readonly excludeDecoratedWith?: readonly string[];
  readonly language?: string;
  readonly limit: number;
  readonly offset?: number;
  readonly repoId?: string;
}

export interface DeadCodePaginationWire {
  readonly has_more?: boolean;
  readonly limit?: number;
  readonly next_args?: Readonly<Record<string, unknown>> | null;
  readonly offset?: number;
  readonly returned?: number;
  readonly total?: number | null;
  readonly total_kind?: string;
}

export interface DeadCodeResponse {
  readonly analysis?: Readonly<Record<string, unknown>>;
  readonly candidate_kind?: string;
  readonly candidate_scan_limit?: number;
  readonly candidate_scan_limit_per_label?: number;
  readonly candidate_scan_pages?: number;
  readonly candidate_scan_rows?: number;
  readonly candidate_scan_truncated?: boolean;
  readonly display_truncated?: boolean;
  readonly docstring_clip_bytes?: number;
  readonly docstring_clipped_rows?: number;
  readonly language?: string;
  readonly limit?: number;
  readonly next_offset?: number | null;
  readonly offset?: number;
  readonly pagination?: DeadCodePaginationWire;
  readonly repo_id?: string;
  readonly results?: readonly DeadCodeRecord[];
  readonly truncated?: boolean;
}

export interface DeadCodeRecord {
  readonly classification?: string;
  readonly docstring_clip_bytes?: number;
  readonly docstring_clipped?: boolean;
  readonly docstring_total_bytes?: number;
  readonly end_line?: number;
  readonly entity_id?: string;
  readonly file_path?: string;
  readonly labels?: readonly string[];
  readonly language?: string;
  readonly name?: string;
  readonly repo_id?: string;
  readonly repo_name?: string;
  readonly start_line?: number;
}

export interface DeadCodeTruth {
  readonly freshness: string;
  readonly level: string;
  readonly profile: string;
}

export interface DeadCodePage {
  readonly analysis: Readonly<Record<string, unknown>>;
  readonly candidateScanLimit: number;
  readonly candidateScanPages: number;
  readonly candidateScanRows: number;
  readonly candidateScanTruncated: boolean;
  readonly displayTruncated: boolean;
  readonly docstringClippedRows: number;
  readonly hasMore: boolean;
  readonly limit: number;
  readonly nextOffset: number | null;
  readonly offset: number;
  readonly rows: readonly FindingRow[];
  readonly truncated: boolean;
  readonly truth: DeadCodeTruth;
}

export async function loadDeadCodePage(
  client: EshuApiClient,
  query: DeadCodeQuery,
  repoNames?: ReadonlyMap<string, string>,
  options?: EshuApiRequestOptions,
): Promise<DeadCodePage> {
  const body = deadCodePostBody(query);
  const env = options?.signal
    ? await client.post<DeadCodeResponse>("/api/v0/code/dead-code", body, {
        signal: options.signal,
      })
    : await client.post<DeadCodeResponse>("/api/v0/code/dead-code", body);
  if (env.error) throw new EshuEnvelopeError(env.error);
  const payload = env.data ?? {};
  const truthLevel = env.truth?.level ?? "derived";
  const offset = readNonNegativeInt(
    payload.offset ?? payload.pagination?.offset,
    query.offset ?? 0,
  );
  const truncated = payload.truncated === true;
  const nextOffset = readBoundedNextOffset(payload, DEAD_CODE_MAX_OFFSET);
  const hasMore = (payload.pagination?.has_more === true || truncated) && nextOffset !== null;
  return {
    analysis: payload.analysis ?? {},
    candidateScanLimit: readNonNegativeInt(payload.candidate_scan_limit, 0),
    candidateScanPages: readNonNegativeInt(payload.candidate_scan_pages, 0),
    candidateScanRows: readNonNegativeInt(payload.candidate_scan_rows, 0),
    candidateScanTruncated: payload.candidate_scan_truncated === true,
    displayTruncated: payload.display_truncated === true,
    docstringClippedRows: readNonNegativeInt(payload.docstring_clipped_rows, 0),
    hasMore,
    limit: readNonNegativeInt(payload.limit, query.limit),
    nextOffset,
    offset,
    rows: deadCodeRowsFromResponse(payload, truthLevel, repoNames),
    truncated,
    truth: {
      freshness: env.truth?.freshness?.state ?? "unknown",
      level: truthLevel,
      profile: env.truth?.profile ?? "unknown",
    },
  };
}

export function deadCodeRowsFromResponse(
  response: DeadCodeResponse | null | undefined,
  truthLevel: TruthLevel,
  repoNames?: ReadonlyMap<string, string>,
): readonly FindingRow[] {
  return (response?.results ?? []).map((row, index) => {
    const filePath = nonEmpty(row.file_path, "unknown");
    const classification = row.classification?.trim();
    return {
      classification,
      detail: `${filePath}${classification ? ` · ${classification}` : ""}`,
      endLine: row.end_line,
      entity: deadCodeRepositoryLabel(row, repoNames),
      entityId: row.entity_id,
      filePath: row.file_path,
      id: row.entity_id ?? `dead-code-${index}`,
      labels: row.labels,
      language: row.language,
      repoId: row.repo_id,
      startLine: row.start_line,
      title: `Unreferenced symbol ${nonEmpty(row.name, "candidate")}`,
      truth: truthLevel,
      type: "Dead code",
    };
  });
}

function deadCodePostBody(
  query: DeadCodeQuery,
): Record<string, string | number | readonly string[]> {
  const body: Record<string, string | number | readonly string[]> = { limit: query.limit };
  if (query.offset !== undefined && query.offset > 0) {
    body.offset = Math.trunc(query.offset);
  }
  const candidateKind = query.candidateKind?.trim();
  if (candidateKind) body.candidate_kind = candidateKind;
  const repoId = query.repoId?.trim();
  if (repoId) body.repo_id = repoId;
  const language = query.language?.trim();
  if (language) body.language = language;
  const excluded = (query.excludeDecoratedWith ?? [])
    .map((item) => item.trim())
    .filter((item) => item.length > 0);
  if (excluded.length > 0) body.exclude_decorated_with = excluded;
  return body;
}

function readBoundedNextOffset(payload: DeadCodeResponse, maxOffset: number): number | null {
  const direct = payload.next_offset;
  if (typeof direct === "number" && Number.isFinite(direct)) {
    const rounded = Math.trunc(direct);
    return rounded >= 0 && rounded <= maxOffset ? rounded : null;
  }
  if (direct === null) return null;
  const fromNextArgs = payload.pagination?.next_args?.offset;
  if (typeof fromNextArgs === "number" && Number.isFinite(fromNextArgs)) {
    const rounded = Math.trunc(fromNextArgs);
    return rounded >= 0 && rounded <= maxOffset ? rounded : null;
  }
  return null;
}

function readNonNegativeInt(value: unknown, fallback: number): number {
  if (typeof value === "number" && Number.isFinite(value) && value >= 0) {
    return Math.trunc(value);
  }
  return fallback;
}

function deadCodeRepositoryLabel(
  row: DeadCodeRecord,
  repoNames?: ReadonlyMap<string, string>,
): string {
  const explicitName = row.repo_name?.trim();
  if (explicitName) return explicitName;
  const repoId = row.repo_id?.trim();
  if (repoId && repoNames?.has(repoId)) return repoNames.get(repoId) ?? repoId;
  return repositoryFallbackLabel(repoId);
}

function repositoryFallbackLabel(repoId: string | undefined): string {
  const id = repoId?.trim();
  if (!id) return "repository";
  const prefixed = id.match(/^repository[:_](.+)$/i);
  if (!prefixed) return id;
  const suffix = prefixed[1] ?? "";
  if (/^r_[0-9a-f]+$/i.test(suffix) || /^r[0-9a-f]+$/i.test(suffix)) return "unresolved repository";
  return suffix || "repository";
}

function nonEmpty(...values: readonly (string | undefined)[]): string {
  return values.find((value) => value !== undefined && value.trim().length > 0)?.trim() ?? "";
}
