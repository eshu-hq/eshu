// api/deadCodeWorkbenchNormalize.ts
// Defensive wire normalizers for POST /api/v0/code/dead-code/cross-repo and
// POST /api/v0/code/dead-code/investigate (#12806).

import {
  DEAD_CODE_INVESTIGATION_MAX_OFFSET,
  DEAD_CODE_MAX_OFFSET,
  type DeadCodeTruth,
} from "./deadCode";
import type {
  CrossRepoBucketKey,
  CrossRepoCandidateRow,
  CrossRepoConsumerCoverage,
  CrossRepoConsumerEvidenceItem,
  CrossRepoDeadCodePage,
  CrossRepoEvidenceDetail,
  CrossRepoIncompleteGap,
  DeadCodeInvestigationPage,
  DeadCodeSourceHandle,
  InvestigationBucketKey,
  InvestigationCandidateRow,
  InvestigationCoverage,
  InvestigationNextCall,
  InvestigationRootPolicy,
} from "./deadCodeWorkbenchTypes";

type WireRecord = Readonly<Record<string, unknown>>;

export function normalizeCrossRepoDeadCodePage(
  raw: unknown,
  fallback: {
    readonly limit: number;
    readonly offset: number;
    readonly repoId: string;
    readonly truth: DeadCodeTruth;
  },
): CrossRepoDeadCodePage {
  const data = asRecord(raw);
  const bucketsRaw = asRecord(data.candidate_buckets);
  const countsRaw = asRecord(data.bucket_counts);
  const dead = readCrossRepoRows(bucketsRaw.dead, "dead");
  const liveByConsumer = readCrossRepoRows(bucketsRaw.live_by_consumer, "live_by_consumer");
  const unknown = readCrossRepoRows(bucketsRaw.unknown, "unknown");
  const suppressed = readCrossRepoRows(bucketsRaw.suppressed, "suppressed");

  const truncated = data.truncated === true;
  const nextOffset = readBoundedNextOffset(data, DEAD_CODE_MAX_OFFSET);
  const pagination = asRecord(data.pagination);
  const hasMore = (pagination.has_more === true || truncated) && nextOffset !== null;
  const detailRaw = readString(data.evidence_detail);
  const evidenceDetail: CrossRepoEvidenceDetail = detailRaw === "handles" ? "handles" : "full";
  const boundaryConsumerEvidence = readEvidenceList(data.boundary_consumer_evidence);

  return {
    analysis: asRecord(data.analysis),
    boundaryConsumerEvidence,
    boundaryConsumerEvidenceCount: readNonNegInt(
      data.boundary_consumer_evidence_count,
      boundaryConsumerEvidence.length,
    ),
    boundaryConsumerEvidenceTruncated: data.boundary_consumer_evidence_truncated === true,
    bucketCounts: {
      dead: readNonNegInt(countsRaw.dead, dead.length),
      liveByConsumer: readNonNegInt(countsRaw.live_by_consumer, liveByConsumer.length),
      suppressed: readNonNegInt(countsRaw.suppressed, suppressed.length),
      suppressedTruncated:
        countsRaw.suppressed_truncated === true || data.suppressed_truncated === true,
      unknown: readNonNegInt(countsRaw.unknown, unknown.length),
    },
    buckets: { dead, liveByConsumer, suppressed, unknown },
    candidateScanLimit: readNonNegInt(data.candidate_scan_limit, 0),
    candidateScanPages: readNonNegInt(data.candidate_scan_pages, 0),
    candidateScanRows: readNonNegInt(data.candidate_scan_rows, 0),
    candidateScanTruncated: data.candidate_scan_truncated === true,
    consumerCoverage: normalizeConsumerCoverage(data.consumer_coverage),
    consumerRepoIds: readStringList(data.consumer_repo_ids),
    displayTruncated: data.display_truncated === true,
    docstringClippedRows: readNonNegInt(data.docstring_clipped_rows, 0),
    evidenceDetail,
    evidenceDetailDrilldown: readStringRecord(data.evidence_detail_drilldown),
    hasMore,
    language: readString(data.language),
    limit: readNonNegInt(data.limit, fallback.limit),
    nextOffset,
    offset: readNonNegInt(data.offset ?? pagination.offset, fallback.offset),
    queryShape: readString(data.query_shape) || "bounded_cross_repo_dead_code",
    repoId: readString(data.repo_id) || fallback.repoId,
    suppressedLimit: readNonNegInt(data.suppressed_limit, 0),
    suppressedTruncated: data.suppressed_truncated === true,
    truncated,
    truth: fallback.truth,
  };
}

export function normalizeDeadCodeInvestigationPage(
  raw: unknown,
  fallback: {
    readonly limit: number;
    readonly offset: number;
    readonly repoId: string;
    readonly truth: DeadCodeTruth;
  },
): DeadCodeInvestigationPage {
  const data = asRecord(raw);
  const bucketsRaw = asRecord(data.candidate_buckets);
  const countsRaw = asRecord(data.bucket_counts);
  const cleanupReady = readInvestigationRows(bucketsRaw.cleanup_ready, "cleanup_ready");
  const ambiguous = readInvestigationRows(bucketsRaw.ambiguous, "ambiguous");
  const suppressed = readInvestigationRows(bucketsRaw.suppressed, "suppressed");

  const truncated = data.truncated === true;
  const nextOffset = readBoundedNextOffset(data, DEAD_CODE_INVESTIGATION_MAX_OFFSET);
  const pagination = asRecord(data.pagination);
  const hasMore = (pagination.has_more === true || truncated) && nextOffset !== null;

  return {
    analysis: asRecord(data.analysis),
    bucketCounts: {
      ambiguous: readNonNegInt(countsRaw.ambiguous, ambiguous.length),
      cleanupReady: readNonNegInt(countsRaw.cleanup_ready, cleanupReady.length),
      suppressed: readNonNegInt(countsRaw.suppressed, suppressed.length),
      suppressedTruncated:
        countsRaw.suppressed_truncated === true || data.suppressed_truncated === true,
    },
    buckets: { ambiguous, cleanupReady, suppressed },
    candidateScanLimit: readNonNegInt(data.candidate_scan_limit, 0),
    candidateScanPages: readNonNegInt(data.candidate_scan_pages, 0),
    candidateScanRows: readNonNegInt(data.candidate_scan_rows, 0),
    candidateScanTruncated: data.candidate_scan_truncated === true,
    coverage: normalizeInvestigationCoverage(data.coverage, {
      limit: readNonNegInt(data.limit, fallback.limit),
      nextOffset,
      offset: readNonNegInt(data.offset ?? pagination.offset, fallback.offset),
      repoId: readString(data.repo_id) || fallback.repoId,
      truncated,
    }),
    displayTruncated: data.display_truncated === true,
    docstringClippedRows: readNonNegInt(data.docstring_clipped_rows, 0),
    exactnessBlockers: readStringListRecord(data.exactness_blockers),
    hasMore,
    language: readString(data.language),
    languageMaturity: readStringRecord(data.language_maturity),
    limit: readNonNegInt(data.limit, fallback.limit),
    nextOffset,
    observedExactnessBlockers: readStringListRecord(data.observed_exactness_blockers),
    offset: readNonNegInt(data.offset ?? pagination.offset, fallback.offset),
    recommendedNextCalls: readNextCalls(data.recommended_next_calls),
    repoId: readString(data.repo_id) || fallback.repoId,
    rootPolicy: normalizeRootPolicy(data.root_policy),
    suppressedLimit: readNonNegInt(data.suppressed_limit, 0),
    suppressedTruncated: data.suppressed_truncated === true,
    truncated,
    truth: fallback.truth,
  };
}

function readCrossRepoRows(raw: unknown, bucket: CrossRepoBucketKey): CrossRepoCandidateRow[] {
  if (!Array.isArray(raw)) return [];
  return raw.map((item, idx) => {
    const rec = asRecord(item);
    const sourceRaw = readString(rec.consumer_evidence_source);
    const consumerEvidenceSource =
      sourceRaw === "entity" || sourceRaw === "repository_boundary" ? sourceRaw : "";
    const consumerEvidence = readEvidenceList(rec.consumer_evidence);
    return {
      bucket,
      classification: readString(rec.classification) || bucket,
      confidenceLabel: readString(rec.confidence_label),
      consumerEvidence,
      consumerEvidenceCount: readNonNegInt(rec.consumer_evidence_count, consumerEvidence.length),
      consumerEvidenceGroupCount: readOptionalInt(rec.consumer_evidence_group_count),
      consumerEvidenceHandlesTruncated: rec.consumer_evidence_handles_truncated === true,
      consumerEvidenceSource,
      docstringClipped: rec.docstring_clipped === true,
      docstringTotalBytes: readOptionalInt(rec.docstring_total_bytes),
      endLine: readNonNegInt(rec.end_line, 0),
      entityId: readString(rec.entity_id) || `${bucket}-${idx}`,
      evidenceCitations: readStringList(rec.evidence_citations),
      filePath: readString(rec.file_path),
      hiddenConsumerEvidenceCount: readNonNegInt(rec.hidden_consumer_evidence_count, 0),
      labels: readStringList(rec.labels),
      language: readString(rec.language),
      name: readString(rec.name) || "candidate",
      needsEvidenceReasons: readStringList(rec.needs_evidence_reasons),
      repoId: readString(rec.repo_id),
      repoName: readString(rec.repo_name),
      sourceHandle: readSourceHandle(rec.source_handle),
      startLine: readNonNegInt(rec.start_line, 0),
      suppressionReasons: readStringList(rec.suppression_reasons),
      testOnlyConsumers: rec.test_only_consumers === true,
    };
  });
}

function readInvestigationRows(
  raw: unknown,
  bucket: InvestigationBucketKey,
): InvestigationCandidateRow[] {
  if (!Array.isArray(raw)) return [];
  return raw.map((item, idx) => {
    const rec = asRecord(item);
    return {
      ambiguityReasons: readStringList(rec.ambiguity_reasons),
      bucket,
      classification: readString(rec.classification) || bucket,
      docstringClipped: rec.docstring_clipped === true,
      docstringTotalBytes: readOptionalInt(rec.docstring_total_bytes),
      endLine: readNonNegInt(rec.end_line, 0),
      entityId: readString(rec.entity_id) || `${bucket}-${idx}`,
      filePath: readString(rec.file_path),
      labels: readStringList(rec.labels),
      language: readString(rec.language),
      name: readString(rec.name) || "candidate",
      permissionHiddenConsumer: rec.permission_hidden_consumer === true,
      repoId: readString(rec.repo_id),
      repoName: readString(rec.repo_name),
      sourceHandle: readSourceHandle(rec.source_handle),
      startLine: readNonNegInt(rec.start_line, 0),
      suppressionReasons: readStringList(rec.suppression_reasons),
      weakIncomingMethod: readString(rec.weak_incoming_method),
      weakIncomingOnly: rec.weak_incoming_only === true,
    };
  });
}

function readEvidenceList(raw: unknown): CrossRepoConsumerEvidenceItem[] {
  if (!Array.isArray(raw)) return [];
  return raw.map((entry) => {
    const rec = asRecord(entry);
    return {
      ambiguous: rec.ambiguous === true,
      citation: readString(rec.citation),
      confidence:
        typeof rec.confidence === "number" && Number.isFinite(rec.confidence)
          ? rec.confidence
          : null,
      confidenceLabel: readString(rec.confidence_label),
      consumerEntityId: readString(rec.consumer_entity_id),
      consumerRepoId: readString(rec.consumer_repo_id),
      consumerRepoName: readString(rec.consumer_repo_name),
      depth: readOptionalInt(rec.depth),
      evidenceFamily: readString(rec.evidence_family) || "code_reachability",
      generationId: readString(rec.generation_id),
      generationStatus: readString(rec.generation_status),
      itemCount: readOptionalInt(rec.item_count),
      needsEvidence: rec.needs_evidence === true,
      observedAt: readString(rec.observed_at),
      reason: readString(rec.reason),
      relationshipType: readString(rec.relationship_type),
      resolutionMethod: readString(rec.resolution_method),
    };
  });
}

function normalizeConsumerCoverage(raw: unknown): CrossRepoConsumerCoverage | null {
  if (raw === null || raw === undefined || typeof raw !== "object" || Array.isArray(raw)) {
    return null;
  }
  const rec = asRecord(raw);
  const incompleteRaw = Array.isArray(rec.incomplete) ? rec.incomplete : [];
  const incomplete: CrossRepoIncompleteGap[] = incompleteRaw.map((entry) => {
    const gap = asRecord(entry);
    return {
      generationId: readString(gap.generation_id),
      nextStep: readString(gap.next_step),
      reason: readString(gap.reason),
      repositoryId: readString(gap.repository_id),
      retryable: gap.retryable === true,
      state: readString(gap.state),
    };
  });
  return {
    complete: rec.complete === true,
    coverageSummary: readString(rec.coverage_summary),
    incomplete,
    incompleteRepoIds: readStringList(rec.incomplete_repo_ids),
    incompleteTruncated: rec.incomplete_truncated === true,
    retryable: rec.retryable === true,
  };
}

function normalizeInvestigationCoverage(
  raw: unknown,
  fallback: {
    readonly limit: number;
    readonly nextOffset: number | null;
    readonly offset: number;
    readonly repoId: string;
    readonly truncated: boolean;
  },
): InvestigationCoverage {
  const rec = asRecord(raw);
  return {
    activeCandidatesSeen: readNonNegInt(rec.active_candidates_seen, 0),
    candidateScanLimit: readNonNegInt(rec.candidate_scan_limit, 0),
    candidateScanPages: readNonNegInt(rec.candidate_scan_pages, 0),
    candidateScanRows: readNonNegInt(rec.candidate_scan_rows, 0),
    candidateScanTruncated: rec.candidate_scan_truncated === true,
    contentCoverageAvailable: rec.content_coverage_available === true,
    contentLastIndexedAt: readString(rec.content_last_indexed_at),
    fileCount: readOptionalInt(rec.file_count),
    freshnessState: readString(rec.freshness_state) || "not_reported",
    language: readString(rec.language),
    limit: readNonNegInt(rec.limit, fallback.limit),
    nextOffset: readOptionalInt(rec.next_offset) ?? fallback.nextOffset,
    offset: readNonNegInt(rec.offset, fallback.offset),
    pagingMode: readString(rec.paging_mode) || "filtered_active_candidate_offset",
    queryShape: readString(rec.query_shape) || "bounded_dead_code_investigation",
    repoId: readString(rec.repo_id) || fallback.repoId,
    scopeType: readString(rec.scope_type) || (fallback.repoId ? "repository" : "whole_index"),
    suppressedLimit: readNonNegInt(rec.suppressed_limit, 0),
    suppressedTruncated: rec.suppressed_truncated === true,
    truncated: rec.truncated === true || fallback.truncated,
  };
}

function normalizeRootPolicy(raw: unknown): InvestigationRootPolicy {
  const rec = asRecord(raw);
  return {
    frameworkRootsFromParserMetadata: readNonNegInt(rec.framework_roots_from_parser_metadata, 0),
    frameworkRootsFromSourceFallback: readNonNegInt(rec.framework_roots_from_source_fallback, 0),
    generatedCodeExcluded: rec.generated_code_excluded === true,
    goSemanticRootsFromParserMetadata: readNonNegInt(rec.go_semantic_roots_from_parser_metadata, 0),
    modeledEntrypoints: readStringList(rec.modeled_entrypoints),
    modeledFrameworkRoots: readStringList(rec.modeled_framework_roots),
    modeledPublicApi: readStringList(rec.modeled_public_api),
    requiresSourceBeforeCleanupDecision: rec.requires_source_before_cleanup_decision !== false,
    rootCategoriesUsed: readStringList(rec.root_categories_used),
    rootsSkippedMissingSource: readNonNegInt(rec.roots_skipped_missing_source, 0),
    testsExcluded: rec.tests_excluded === true,
  };
}

function readNextCalls(raw: unknown): InvestigationNextCall[] {
  if (!Array.isArray(raw)) return [];
  return raw
    .map((entry) => {
      const rec = asRecord(entry);
      const tool = readString(rec.tool);
      if (!tool) return null;
      return {
        arguments: asRecord(rec.arguments),
        reason: readString(rec.reason),
        tool,
      };
    })
    .filter((entry): entry is InvestigationNextCall => entry !== null);
}

function readSourceHandle(raw: unknown): DeadCodeSourceHandle | null {
  if (raw === null || raw === undefined || typeof raw !== "object" || Array.isArray(raw)) {
    return null;
  }
  const rec = asRecord(raw);
  const relativePath = readString(rec.relative_path);
  const repoId = readString(rec.repo_id);
  const entityId = readString(rec.entity_id);
  if (!relativePath && !repoId && !entityId) return null;
  return {
    endLine: readNonNegInt(rec.end_line, 0),
    entityId,
    relativePath,
    repoId,
    startLine: readNonNegInt(rec.start_line, 0),
  };
}

function readBoundedNextOffset(data: WireRecord, maxOffset: number): number | null {
  const direct = data.next_offset;
  if (typeof direct === "number" && Number.isFinite(direct)) {
    const rounded = Math.trunc(direct);
    return rounded >= 0 && rounded <= maxOffset ? rounded : null;
  }
  if (direct === null) return null;
  const pagination = asRecord(data.pagination);
  const nextArgs = asRecord(pagination.next_args);
  const nested = nextArgs.offset;
  if (typeof nested === "number" && Number.isFinite(nested)) {
    const rounded = Math.trunc(nested);
    return rounded >= 0 && rounded <= maxOffset ? rounded : null;
  }
  return null;
}

function asRecord(value: unknown): WireRecord {
  if (value !== null && typeof value === "object" && !Array.isArray(value)) {
    return value as WireRecord;
  }
  return {};
}

function readString(value: unknown): string {
  return typeof value === "string" ? value.trim() : "";
}

function readStringList(value: unknown): string[] {
  if (!Array.isArray(value)) return [];
  return value.filter((item): item is string => typeof item === "string" && item.trim().length > 0);
}

function readStringRecord(value: unknown): Record<string, string> {
  const rec = asRecord(value);
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(rec)) {
    if (typeof v === "string") out[k] = v;
  }
  return out;
}

function readStringListRecord(value: unknown): Record<string, readonly string[]> {
  const rec = asRecord(value);
  const out: Record<string, readonly string[]> = {};
  for (const [k, v] of Object.entries(rec)) {
    const list = readStringList(v);
    if (list.length > 0) out[k] = list;
  }
  return out;
}

function readNonNegInt(value: unknown, fallback: number): number {
  if (typeof value === "number" && Number.isFinite(value) && value >= 0) {
    return Math.trunc(value);
  }
  return fallback;
}

function readOptionalInt(value: unknown): number | null {
  if (typeof value === "number" && Number.isFinite(value)) {
    return Math.trunc(value);
  }
  return null;
}
