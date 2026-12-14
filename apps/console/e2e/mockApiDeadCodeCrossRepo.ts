// mockApiDeadCodeCrossRepo.ts — Cross-repo & investigation mock builders for
// Playwright E2E /dead-code routes (#12806).

import {
  MOCK_BOUNDARY_EVIDENCE,
  MOCK_CROSS_REPO_ENTRIES,
  MOCK_DEAD_CODE_CANDIDATES,
  MOCK_EXACTNESS_BLOCKERS,
  MOCK_LANGUAGE_MATURITY,
  MOCK_SUPPRESSED_CANDIDATES,
  type MockCrossRepoEvidence,
  type MockDeadCodeCandidate,
} from "./mockApiDeadCodeData.ts";

export const DEAD_CODE_MAX_OFFSET = 2499;
export const DEAD_CODE_INVESTIGATION_MAX_OFFSET = 2000;
export const DEAD_CODE_MAX_LIMIT = 500;

export type MockDeadCodeResponse =
  | { readonly capability: string; readonly data: unknown; readonly status: 200 }
  | { readonly capability: string; readonly error: string; readonly status: 400 };

export function buildCrossRepoDeadCodeResponse(body: unknown): MockDeadCodeResponse {
  const capability = "code_quality.dead_code";
  const req = asRecord(body);
  const repoId = readStr(req.repo_id);
  if (!repoId) return badRequest(capability, "repo_id is required");

  const limitRes = parseLimit(req.limit);
  if (!limitRes.ok) return badRequest(capability, limitRes.error);
  const limit = limitRes.value;

  const offset = readInt(req.offset, 0);
  if (offset < 0) return badRequest(capability, "offset must be >= 0");
  if (offset > DEAD_CODE_MAX_OFFSET) {
    return badRequest(capability, `offset must be <= ${DEAD_CODE_MAX_OFFSET}`);
  }

  const detailRaw = typeof req.evidence_detail === "string" ? req.evidence_detail : "";
  if (detailRaw !== "" && detailRaw !== "full" && detailRaw !== "handles") {
    return badRequest(
      capability,
      `invalid cross-repo dead-code evidence_detail: "${detailRaw}" is not one of full, handles`,
    );
  }
  const detail: "full" | "handles" = detailRaw === "handles" ? "handles" : "full";
  const language = normalizeLang(readStr(req.language));
  const consumers = readList(req.consumer_repo_ids);
  const excluded = readLowerSet(req.exclude_decorated_with);

  const matched = MOCK_CROSS_REPO_ENTRIES.filter((entry) =>
    matchesFilters(entry.candidate, { candidateKind: "", excluded, language, repoId }),
  );
  const page = matched.slice(offset, offset + limit);
  const displayTruncated = offset + page.length < matched.length;
  const nextOffset =
    displayTruncated && offset + page.length <= DEAD_CODE_MAX_OFFSET ? offset + page.length : null;

  const dead: Record<string, unknown>[] = [];
  const liveByConsumer: Record<string, unknown>[] = [];
  const unknown: Record<string, unknown>[] = [];
  let boundaryUsed = false;

  for (const entry of page) {
    const filteredEvidence =
      consumers.length > 0
        ? entry.consumer_evidence.filter((ev) => consumers.includes(ev.consumer_repo_id))
        : entry.consumer_evidence;
    if (entry.consumer_evidence_source === "repository_boundary") boundaryUsed = true;
    const groupedHandles = detail === "handles" ? shapeHandles(filteredEvidence) : null;
    const shaped = groupedHandles ? groupedHandles.items : filteredEvidence;
    const row: Record<string, unknown> = {
      ...stripInternal(entry.candidate),
      classification:
        entry.bucket === "unknown"
          ? "unknown_needs_evidence"
          : entry.bucket === "live_by_consumer"
            ? "live_by_consumer"
            : "dead",
      confidence_label: entry.confidence_label,
      consumer_evidence: shaped,
      consumer_evidence_count:
        entry.consumer_evidence_source === "repository_boundary" ? 0 : filteredEvidence.length,
      consumer_evidence_source: entry.consumer_evidence_source,
      source_handle: handleOf(entry.candidate),
    };
    if (groupedHandles) {
      row.consumer_evidence_group_count = groupedHandles.totalGroups;
      if (groupedHandles.truncated) row.consumer_evidence_handles_truncated = true;
    }
    if (entry.hidden_consumer_evidence_count) {
      row.hidden_consumer_evidence_count = entry.hidden_consumer_evidence_count;
    }
    if (entry.test_only_consumers && consumers.length === 0) {
      row.test_only_consumers = true;
    }
    if (entry.bucket === "unknown") {
      row.needs_evidence_reasons = entry.needs_evidence_reasons ?? ["consumer_coverage_incomplete"];
      unknown.push(row);
    } else if (entry.bucket === "live_by_consumer") {
      liveByConsumer.push(row);
    } else {
      row.evidence_citations = [
        `content_entities:${entry.candidate.repo_id}/${entry.candidate.entity_id}`,
        "code_reachability_rows:no_active_cross_repo_consumer_evidence",
      ];
      dead.push(row);
    }
  }

  const suppressedLimit = Math.min(limit, 50);
  const suppressed = MOCK_SUPPRESSED_CANDIDATES.filter((row) =>
    matchesFilters(row, { candidateKind: "", excluded, language, repoId }),
  )
    .slice(0, suppressedLimit)
    .map((row) => ({
      ...stripInternal(row),
      source_handle: handleOf(row),
      suppression_reasons: row.suppression_reasons,
    }));

  const boundaryItems = boundaryUsed ? MOCK_BOUNDARY_EVIDENCE : [];
  const boundaryPayload =
    detail === "handles"
      ? boundaryItems.map((ev) => ({
          confidence_label: ev.confidence_label,
          consumer_repo_id: ev.consumer_repo_id,
          evidence_family: ev.evidence_family,
          item_count: 1,
          relationship_type: ev.relationship_type,
        }))
      : boundaryItems;

  return {
    capability,
    data: {
      analysis: buildAnalysis(language, excluded.size > 0),
      boundary_consumer_evidence: boundaryPayload,
      boundary_consumer_evidence_count: boundaryItems.length,
      bucket_counts: {
        dead: dead.length,
        live_by_consumer: liveByConsumer.length,
        suppressed: suppressed.length,
        unknown: unknown.length,
      },
      candidate_buckets: { dead, live_by_consumer: liveByConsumer, suppressed, unknown },
      candidate_scan_limit: 2500,
      candidate_scan_limit_per_label: 2500,
      candidate_scan_pages: 1,
      candidate_scan_rows: matched.length,
      candidate_scan_truncated: false,
      consumer_coverage: {
        complete: true,
        coverage_summary: "All covered consumer repositories have current reachability snapshots.",
        incomplete: [],
        incomplete_repo_ids: [],
        incomplete_truncated: false,
        retryable: false,
      },
      consumer_repo_ids: consumers,
      display_truncated: displayTruncated,
      docstring_clip_bytes: 512,
      docstring_clipped_rows: page.filter((e) => e.candidate.docstring_clipped === true).length,
      evidence_detail: detail,
      ...(detail === "handles"
        ? {
            evidence_detail_drilldown: {
              full_rows:
                "repeat with evidence_detail full; narrow with consumer_repo_ids and limit",
            },
          }
        : {}),
      language,
      limit,
      next_offset: nextOffset,
      offset,
      pagination: {
        has_more: nextOffset !== null,
        limit,
        next_args: nextOffset !== null ? { offset: nextOffset } : null,
        offset,
        returned: page.length,
        total: offset + page.length,
        total_kind: "lower_bound",
      },
      query_shape: "bounded_cross_repo_dead_code",
      repo_id: repoId,
      suppressed_limit: suppressedLimit,
      suppressed_truncated: false,
      truncated: displayTruncated,
    },
    status: 200,
  };
}

export function buildDeadCodeInvestigationResponse(body: unknown): MockDeadCodeResponse {
  const capability = "code_quality.dead_code";
  const req = asRecord(body);
  const limitRes = parseLimit(req.limit);
  if (!limitRes.ok) return badRequest(capability, limitRes.error);
  const limit = limitRes.value;

  const offset = readInt(req.offset, 0);
  if (offset < 0) return badRequest(capability, "offset must be >= 0");
  if (offset > DEAD_CODE_INVESTIGATION_MAX_OFFSET) {
    return badRequest(capability, `offset must be <= ${DEAD_CODE_INVESTIGATION_MAX_OFFSET}`);
  }

  const repoId = readStr(req.repo_id);
  const language = normalizeLang(readStr(req.language));
  const excluded = readLowerSet(req.exclude_decorated_with);

  const matched = MOCK_DEAD_CODE_CANDIDATES.filter((row) =>
    matchesFilters(row, { candidateKind: "", excluded, language, repoId }),
  );
  const page = matched.slice(offset, offset + limit);
  const displayTruncated = offset + page.length < matched.length;
  const nextOffset =
    displayTruncated && offset + limit <= DEAD_CODE_INVESTIGATION_MAX_OFFSET
      ? offset + limit
      : null;

  const cleanupReady: Record<string, unknown>[] = [];
  const ambiguous: Record<string, unknown>[] = [];
  for (const row of page) {
    const isTs = row.language === "typescript";
    const isJs = row.language === "javascript";
    if (row.classification === "unused" && !isTs && !isJs) {
      cleanupReady.push({ ...stripInternal(row), source_handle: handleOf(row) });
    } else {
      ambiguous.push({
        ...stripInternal(row),
        ambiguity_reasons: row.ambiguity_reasons ?? [
          isTs
            ? "typescript_dead_code_precision_unvalidated"
            : isJs
              ? "javascript_dead_code_precision_unvalidated"
              : "derived_dead_code_truth",
        ],
        classification: "ambiguous",
        source_handle: handleOf(row),
      });
    }
  }

  const suppressedLimit = Math.min(limit, 50);
  const suppressed = MOCK_SUPPRESSED_CANDIDATES.filter((row) =>
    matchesFilters(row, { candidateKind: "", excluded, language, repoId }),
  )
    .slice(0, suppressedLimit)
    .map((row) => ({
      ...stripInternal(row),
      source_handle: handleOf(row),
      suppression_reasons: row.suppression_reasons,
    }));

  const first = cleanupReady[0] ?? ambiguous[0];
  return {
    capability,
    data: {
      analysis: buildAnalysis(language, excluded.size > 0),
      bucket_counts: {
        ambiguous: ambiguous.length,
        cleanup_ready: cleanupReady.length,
        suppressed: suppressed.length,
      },
      candidate_buckets: { ambiguous, cleanup_ready: cleanupReady, suppressed },
      candidate_scan_limit: 2500,
      candidate_scan_limit_per_label: 2500,
      candidate_scan_pages: 1,
      candidate_scan_rows: matched.length,
      candidate_scan_truncated: false,
      coverage: {
        active_candidates_seen: offset + page.length,
        candidate_scan_limit: 2500,
        candidate_scan_pages: 1,
        candidate_scan_rows: matched.length,
        candidate_scan_truncated: false,
        content_coverage_available: Boolean(repoId),
        freshness_state: repoId ? "content_index_available" : "not_reported",
        language,
        limit,
        offset,
        paging_mode: "filtered_active_candidate_offset",
        query_shape: "bounded_dead_code_investigation",
        repo_id: repoId,
        scope_type: repoId ? "repository" : "whole_index",
        suppressed_limit: suppressedLimit,
        suppressed_truncated: false,
        truncated: displayTruncated,
      },
      display_truncated: displayTruncated,
      docstring_clip_bytes: 512,
      docstring_clipped_rows: page.filter((r) => r.docstring_clipped === true).length,
      exactness_blockers: filterLangMap(language, MOCK_EXACTNESS_BLOCKERS),
      language,
      language_maturity: filterLangMap(language, MOCK_LANGUAGE_MATURITY),
      limit,
      next_offset: nextOffset,
      observed_exactness_blockers: filterLangMap(language, MOCK_EXACTNESS_BLOCKERS),
      offset,
      pagination: {
        has_more: nextOffset !== null,
        limit,
        next_args: nextOffset !== null ? { offset: nextOffset } : null,
        offset,
        returned: page.length,
        total: offset + page.length,
        total_kind: "lower_bound",
      },
      recommended_next_calls: first
        ? [
            {
              arguments: { entity_id: first.entity_id },
              reason: "Read exact source before making any cleanup decision.",
              tool: "get_entity_content",
            },
          ]
        : [],
      repo_id: repoId,
      root_policy: {
        framework_roots_from_parser_metadata: 2,
        framework_roots_from_source_fallback: 0,
        generated_code_excluded: true,
        go_semantic_roots_from_parser_metadata: 1,
        modeled_entrypoints: ["go:main"],
        modeled_framework_roots: ["express_route"],
        modeled_public_api: ["go_exported_package_symbols"],
        requires_source_before_cleanup_decision: true,
        root_categories_used: ["entrypoints", "framework_roots", "public_api"],
        roots_skipped_missing_source: 0,
        tests_excluded: true,
      },
      suppressed_limit: suppressedLimit,
      suppressed_truncated: false,
      truncated: displayTruncated,
    },
    status: 200,
  };
}

export function buildAnalysis(
  language: string,
  userOverridesApplied: boolean,
): Record<string, unknown> {
  return {
    dead_code_language_exactness_blockers: filterLangMap(language, MOCK_EXACTNESS_BLOCKERS),
    dead_code_language_maturity: filterLangMap(language, MOCK_LANGUAGE_MATURITY),
    dead_code_observed_exactness_blockers: filterLangMap(language, MOCK_EXACTNESS_BLOCKERS),
    generated_code_excluded: true,
    tests_excluded: true,
    user_overrides_applied: userOverridesApplied,
  };
}

export function matchesFilters(
  row: MockDeadCodeCandidate,
  f: {
    readonly candidateKind: string;
    readonly excluded: ReadonlySet<string>;
    readonly language: string;
    readonly repoId: string;
  },
): boolean {
  if (f.repoId && row.repo_id !== f.repoId && row.repo_name !== f.repoId) return false;
  if (f.language && row.language.toLowerCase() !== f.language) return false;
  if (f.candidateKind && !row.labels.includes(f.candidateKind)) return false;
  if (f.excluded.size > 0 && row.decorators) {
    for (const dec of row.decorators) {
      if (f.excluded.has(dec.toLowerCase())) return false;
    }
  }
  return true;
}

export function stripInternal(row: MockDeadCodeCandidate): Record<string, unknown> {
  const { decorators: _d, ...rest } = row;
  return { ...rest };
}

export function parseLimit(
  raw: unknown,
): { readonly ok: true; readonly value: number } | { readonly error: string; readonly ok: false } {
  if (raw === undefined || raw === null) return { ok: true, value: 100 };
  if (typeof raw !== "number" || !Number.isFinite(raw)) {
    return { error: "limit must be >= 1", ok: false };
  }
  const n = Math.trunc(raw);
  if (n < 1) return { error: "limit must be >= 1", ok: false };
  return { ok: true, value: Math.min(n, DEAD_CODE_MAX_LIMIT) };
}

export function badRequest(capability: string, error: string): MockDeadCodeResponse {
  return { capability, error, status: 400 };
}

export function asRecord(v: unknown): Readonly<Record<string, unknown>> {
  return v !== null && typeof v === "object" && !Array.isArray(v)
    ? (v as Readonly<Record<string, unknown>>)
    : {};
}

export function readStr(v: unknown): string {
  return typeof v === "string" ? v.trim() : "";
}

export function readInt(v: unknown, fallback: number): number {
  return typeof v === "number" && Number.isFinite(v) ? Math.trunc(v) : fallback;
}

export function readList(v: unknown): string[] {
  if (!Array.isArray(v)) return [];
  return v
    .filter((i): i is string => typeof i === "string")
    .map((i) => i.trim())
    .filter(Boolean);
}

export function readLowerSet(v: unknown): ReadonlySet<string> {
  return new Set(readList(v).map((i) => i.replace(/^@/, "").toLowerCase()));
}

export function normalizeLang(lang: string): string {
  const lower = lang.trim().toLowerCase();
  return lower === "c#" || lower === "csharp" ? "c_sharp" : lower;
}

export function shapeHandles(items: readonly MockCrossRepoEvidence[]): {
  readonly items: readonly Record<string, unknown>[];
  readonly totalGroups: number;
  readonly truncated: boolean;
} {
  const map = new Map<
    string,
    {
      confidence: number;
      confidence_label: string;
      consumer_repo_id: string;
      evidence_family: string;
      item_count: number;
      relationship_type: string;
    }
  >();
  for (const ev of items) {
    const key = `${ev.consumer_repo_id}|${ev.relationship_type}|${ev.evidence_family}`;
    const existing = map.get(key);
    if (!existing) {
      map.set(key, {
        confidence: ev.confidence,
        confidence_label: ev.confidence_label,
        consumer_repo_id: ev.consumer_repo_id,
        evidence_family: ev.evidence_family,
        item_count: 1,
        relationship_type: ev.relationship_type,
      });
    } else {
      existing.item_count += 1;
      if (ev.confidence > existing.confidence) {
        existing.confidence = ev.confidence;
        existing.confidence_label = ev.confidence_label;
      }
    }
  }
  const all = [...map.values()].sort(
    (a, b) => b.confidence - a.confidence || b.item_count - a.item_count,
  );
  return {
    items: all.slice(0, 5).map(({ confidence: _c, ...rest }) => rest),
    totalGroups: all.length,
    truncated: all.length > 5,
  };
}

function filterLangMap<T>(
  language: string,
  source: Readonly<Record<string, T>>,
): Record<string, T> {
  if (!language) return { ...source };
  if (language in source) {
    const val = source[language];
    return val !== undefined ? { [language]: val } : {};
  }
  return {};
}

function handleOf(row: MockDeadCodeCandidate): Record<string, unknown> {
  return {
    end_line: row.end_line,
    entity_id: row.entity_id,
    relative_path: row.file_path,
    repo_id: row.repo_id,
    start_line: row.start_line,
  };
}
