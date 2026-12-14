// api/demoDeadCodeHandlers.ts
// Cross-repo and investigation demo handlers for /dead-code (#12806).

import { DEAD_CODE_INVESTIGATION_MAX_OFFSET, DEAD_CODE_MAX_OFFSET } from "./deadCode";
import {
  DEMO_BOUNDARY_EVIDENCE,
  DEMO_CROSS_REPO_ENTRIES,
  DEMO_DEAD_CODE_CANDIDATES,
  DEMO_EXACTNESS_BLOCKERS,
  DEMO_LANGUAGE_MATURITY,
  DEMO_SUPPRESSED_CANDIDATES,
  type DemoCrossRepoEvidenceWire,
  type DemoDeadCodeCandidateWire,
} from "./demoDeadCodeData";
import {
  buildDemoAnalysis,
  fail,
  filterLanguageMap,
  matchesCommonFilters,
  normalizeLanguage,
  parseLimit,
  readLowerStringSet,
  readOptionalInt,
  readString,
  readStringList,
  stripInternalFields,
  type DemoDeadCodeOutcome,
} from "./demoDeadCodeFixtures";

export function handleDemoCrossRepo(req: Readonly<Record<string, unknown>>): DemoDeadCodeOutcome {
  const capability = "code_quality.dead_code";
  const repoId = readString(req.repo_id);
  if (!repoId) return fail(capability, "repo_id is required");

  const limitRes = parseLimit(req.limit);
  if (!limitRes.ok) return fail(capability, limitRes.detail);
  const limit = limitRes.value;

  const offset = readOptionalInt(req.offset, 0);
  if (offset < 0) return fail(capability, "offset must be >= 0");
  if (offset > DEAD_CODE_MAX_OFFSET) {
    return fail(capability, `offset must be <= ${DEAD_CODE_MAX_OFFSET}`);
  }

  const detailRaw = typeof req.evidence_detail === "string" ? req.evidence_detail : "";
  if (detailRaw !== "" && detailRaw !== "full" && detailRaw !== "handles") {
    return fail(
      capability,
      `invalid cross-repo dead-code evidence_detail: "${detailRaw}" is not one of full, handles`,
    );
  }
  const evidenceDetail: "full" | "handles" = detailRaw === "handles" ? "handles" : "full";
  const language = normalizeLanguage(readString(req.language));
  const consumerRepoIds = readStringList(req.consumer_repo_ids);
  const excludedDecorators = readLowerStringSet(req.exclude_decorated_with);

  const matched = DEMO_CROSS_REPO_ENTRIES.filter((entry) =>
    matchesCommonFilters(entry.candidate, {
      candidateKind: "",
      excludedDecorators,
      language,
      repoId,
    }),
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
      consumerRepoIds.length > 0
        ? entry.consumer_evidence.filter((ev) => consumerRepoIds.includes(ev.consumer_repo_id))
        : entry.consumer_evidence;
    if (entry.consumer_evidence_source === "repository_boundary") {
      boundaryUsed = true;
    }
    const groupedHandles =
      evidenceDetail === "handles" ? groupEvidenceHandles(filteredEvidence) : null;
    const shapedEvidence = groupedHandles ? groupedHandles.items : filteredEvidence;
    const row: Record<string, unknown> = {
      ...stripInternalFields(entry.candidate),
      classification:
        entry.bucket === "unknown"
          ? "unknown_needs_evidence"
          : entry.bucket === "live_by_consumer"
            ? "live_by_consumer"
            : "dead",
      confidence_label: entry.confidence_label,
      consumer_evidence: shapedEvidence,
      consumer_evidence_count:
        entry.consumer_evidence_source === "repository_boundary" ? 0 : filteredEvidence.length,
      consumer_evidence_source: entry.consumer_evidence_source,
      source_handle: sourceHandle(entry.candidate),
    };
    if (groupedHandles) {
      row.consumer_evidence_group_count = groupedHandles.totalGroups;
      if (groupedHandles.truncated) row.consumer_evidence_handles_truncated = true;
    }
    if (entry.hidden_consumer_evidence_count) {
      row.hidden_consumer_evidence_count = entry.hidden_consumer_evidence_count;
    }
    if (entry.test_only_consumers && consumerRepoIds.length === 0) {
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
  const suppressed = DEMO_SUPPRESSED_CANDIDATES.filter((row) =>
    matchesCommonFilters(row, { candidateKind: "", excludedDecorators, language, repoId }),
  )
    .slice(0, suppressedLimit)
    .map((row) => ({
      ...stripInternalFields(row),
      source_handle: sourceHandle(row),
      suppression_reasons: row.suppression_reasons,
    }));

  const boundaryItems = boundaryUsed ? DEMO_BOUNDARY_EVIDENCE : [];
  const boundaryPayload =
    evidenceDetail === "handles"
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
      analysis: buildDemoAnalysis(language, excludedDecorators.size > 0),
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
        complete: false,
        coverage_summary:
          "1 consumer repository (repository:analytics-worker) has no reachability snapshot yet; wait for indexing or narrow consumer_repo_ids.",
        incomplete: [
          {
            generation_id: "gen-demo-009",
            next_step: "Wait for reachability reduction or narrow consumer_repo_ids.",
            reason: "The active generation has code edges but no reachability watermark yet.",
            repository_id: "repository:analytics-worker",
            retryable: true,
            state: "no_snapshot_yet",
          },
        ],
        incomplete_repo_ids: ["repository:analytics-worker"],
        incomplete_truncated: false,
        retryable: true,
      },
      consumer_repo_ids: consumerRepoIds,
      display_truncated: displayTruncated,
      docstring_clip_bytes: 512,
      docstring_clipped_rows: page.filter((e) => e.candidate.docstring_clipped === true).length,
      evidence_detail: evidenceDetail,
      ...(evidenceDetail === "handles"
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
    ok: true,
  };
}

export function handleDemoInvestigate(req: Readonly<Record<string, unknown>>): DemoDeadCodeOutcome {
  const capability = "code_quality.dead_code";
  const limitRes = parseLimit(req.limit);
  if (!limitRes.ok) return fail(capability, limitRes.detail);
  const limit = limitRes.value;

  const offset = readOptionalInt(req.offset, 0);
  if (offset < 0) return fail(capability, "offset must be >= 0");
  if (offset > DEAD_CODE_INVESTIGATION_MAX_OFFSET) {
    return fail(capability, `offset must be <= ${DEAD_CODE_INVESTIGATION_MAX_OFFSET}`);
  }

  const repoId = readString(req.repo_id);
  const language = normalizeLanguage(readString(req.language));
  const excludedDecorators = readLowerStringSet(req.exclude_decorated_with);

  const matched = DEMO_DEAD_CODE_CANDIDATES.filter((row) =>
    matchesCommonFilters(row, { candidateKind: "", excludedDecorators, language, repoId }),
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
      cleanupReady.push({ ...stripInternalFields(row), source_handle: sourceHandle(row) });
    } else {
      ambiguous.push({
        ...stripInternalFields(row),
        ambiguity_reasons: row.ambiguity_reasons ?? [
          isTs
            ? "typescript_dead_code_precision_unvalidated"
            : isJs
              ? "javascript_dead_code_precision_unvalidated"
              : "derived_dead_code_truth",
        ],
        classification: "ambiguous",
        source_handle: sourceHandle(row),
      });
    }
  }

  const suppressedLimit = Math.min(limit, 50);
  const suppressed = DEMO_SUPPRESSED_CANDIDATES.filter((row) =>
    matchesCommonFilters(row, { candidateKind: "", excludedDecorators, language, repoId }),
  )
    .slice(0, suppressedLimit)
    .map((row) => ({
      ...stripInternalFields(row),
      source_handle: sourceHandle(row),
      suppression_reasons: row.suppression_reasons,
    }));

  const firstActive = cleanupReady[0] ?? ambiguous[0];
  const recommendedNextCalls = firstActive
    ? [
        {
          arguments: { entity_id: firstActive.entity_id },
          reason: "Read exact source before making any cleanup decision.",
          tool: "get_entity_content",
        },
        {
          arguments: { direction: "incoming", entity_id: firstActive.entity_id },
          reason: "Verify incoming call and reference evidence per admitted relationship type.",
          tool: "get_code_relationship_story",
        },
      ]
    : [];

  return {
    capability,
    data: {
      analysis: buildDemoAnalysis(language, excludedDecorators.size > 0),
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
        ...(repoId ? { content_last_indexed_at: "2026-12-10T15:00:00Z", file_count: 148 } : {}),
        freshness_state: repoId ? "content_index_available" : "not_reported",
        language,
        limit,
        ...(nextOffset !== null ? { next_offset: nextOffset } : {}),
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
      exactness_blockers: filterLanguageMap(language, DEMO_EXACTNESS_BLOCKERS),
      language,
      language_maturity: filterLanguageMap(language, DEMO_LANGUAGE_MATURITY),
      limit,
      next_offset: nextOffset,
      observed_exactness_blockers: filterLanguageMap(language, DEMO_EXACTNESS_BLOCKERS),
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
      recommended_next_calls: recommendedNextCalls,
      repo_id: repoId,
      root_policy: {
        framework_roots_from_parser_metadata: 4,
        framework_roots_from_source_fallback: 1,
        generated_code_excluded: true,
        go_semantic_roots_from_parser_metadata: 2,
        modeled_entrypoints: ["go:main", "go:init", "python:__main__"],
        modeled_framework_roots: ["express_route", "go_http_handler"],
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
    ok: true,
  };
}

function sourceHandle(row: DemoDeadCodeCandidateWire): Record<string, unknown> {
  return {
    end_line: row.end_line,
    entity_id: row.entity_id,
    relative_path: row.file_path,
    repo_id: row.repo_id,
    start_line: row.start_line,
  };
}

export function groupEvidenceHandles(items: readonly DemoCrossRepoEvidenceWire[]): {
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
  for (const item of items) {
    const key = `${item.consumer_repo_id}|${item.relationship_type}|${item.evidence_family}`;
    const existing = map.get(key);
    if (!existing) {
      map.set(key, {
        confidence: item.confidence,
        confidence_label: item.confidence_label,
        consumer_repo_id: item.consumer_repo_id,
        evidence_family: item.evidence_family,
        item_count: 1,
        relationship_type: item.relationship_type,
      });
    } else {
      existing.item_count += 1;
      if (item.confidence > existing.confidence) {
        existing.confidence = item.confidence;
        existing.confidence_label = item.confidence_label;
      }
    }
  }
  const allGroups = [...map.values()].sort(
    (a, b) => b.confidence - a.confidence || b.item_count - a.item_count,
  );
  return {
    items: allGroups.slice(0, 5).map(({ confidence: _c, ...rest }) => rest),
    totalGroups: allGroups.length,
    truncated: allGroups.length > 5,
  };
}
