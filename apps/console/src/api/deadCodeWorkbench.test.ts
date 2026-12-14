// api/deadCodeWorkbench.test.ts
import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "./client";
import { loadCrossRepoDeadCode, loadDeadCodeInvestigation } from "./deadCodeWorkbench";

describe("deadCodeWorkbench loaders", () => {
  it("loads cross-repo dead-code buckets, boundary evidence, consumer coverage, and bounded next_offset", async () => {
    const controller = new AbortController();
    const post = vi.fn(async () => ({
      data: {
        analysis: { tests_excluded: true },
        boundary_consumer_evidence: [
          {
            confidence_label: "medium",
            consumer_repo_id: "repository:payments-api",
            evidence_family: "repository_boundary",
            item_count: 1,
            relationship_type: "IMPORTS_PACKAGE",
          },
        ],
        boundary_consumer_evidence_count: 1,
        bucket_counts: {
          dead: 1,
          live_by_consumer: 1,
          suppressed: 1,
          suppressed_truncated: false,
          unknown: 1,
        },
        candidate_buckets: {
          dead: [
            {
              classification: "dead",
              confidence_label: "medium",
              consumer_evidence: [],
              consumer_evidence_count: 0,
              consumer_evidence_source: "entity",
              end_line: 40,
              entity_id: "fn:dead-1",
              evidence_citations: ["content_entities:repo/fn:dead-1"],
              file_path: "src/dead.ts",
              labels: ["Function"],
              language: "typescript",
              name: "deadFn",
              repo_id: "repository:checkout-service",
              repo_name: "checkout-service",
              start_line: 10,
            },
          ],
          live_by_consumer: [
            {
              classification: "live_by_consumer",
              confidence_label: "high",
              consumer_evidence: [
                {
                  confidence_label: "high",
                  consumer_repo_id: "repository:payments-api",
                  evidence_family: "code_reachability",
                  item_count: 2,
                  relationship_type: "CALLS",
                },
              ],
              consumer_evidence_count: 2,
              consumer_evidence_group_count: 1,
              consumer_evidence_source: "entity",
              entity_id: "fn:live-1",
              file_path: "src/live.ts",
              labels: ["Function"],
              language: "typescript",
              name: "liveFn",
              repo_id: "repository:checkout-service",
              test_only_consumers: true,
            },
          ],
          suppressed: [
            {
              classification: "excluded",
              entity_id: "fn:sup-1",
              file_path: "src/health.ts",
              name: "healthCheck",
              repo_id: "repository:checkout-service",
              suppression_reasons: ["modeled_root:http_route_handler"],
            },
          ],
          unknown: [
            {
              classification: "unknown_needs_evidence",
              confidence_label: "unknown",
              consumer_evidence: [],
              consumer_evidence_count: 0,
              consumer_evidence_source: "repository_boundary",
              entity_id: "fn:unk-1",
              file_path: "src/unk.ts",
              hidden_consumer_evidence_count: 1,
              name: "unkFn",
              needs_evidence_reasons: ["permission_hidden_consumer"],
              repo_id: "repository:checkout-service",
            },
          ],
        },
        consumer_coverage: {
          complete: false,
          coverage_summary: "1 consumer repository has no reachability snapshot yet.",
          incomplete: [
            {
              generation_id: "gen-1",
              next_step: "Wait for indexing.",
              reason: "No watermark yet.",
              repository_id: "repository:analytics",
              retryable: true,
              state: "no_snapshot_yet",
            },
          ],
          incomplete_repo_ids: ["repository:analytics"],
          incomplete_truncated: false,
          retryable: true,
        },
        consumer_repo_ids: ["repository:payments-api"],
        evidence_detail: "handles",
        evidence_detail_drilldown: { full_rows: "repeat with evidence_detail full" },
        limit: 25,
        next_offset: 25,
        offset: 0,
        pagination: { has_more: true, limit: 25, next_args: { offset: 25 }, offset: 0 },
        repo_id: "repository:checkout-service",
        truncated: true,
      },
      error: null,
      truth: {
        capability: "code_quality.dead_code",
        freshness: { state: "fresh" },
        level: "derived",
        profile: "production",
      },
    }));
    const client = { post } as unknown as EshuApiClient;

    const page = await loadCrossRepoDeadCode(
      client,
      {
        consumerRepoIds: ["repository:payments-api"],
        evidenceDetail: "handles",
        excludeDecoratedWith: ["deprecated"],
        language: "typescript",
        limit: 25,
        repoId: "repository:checkout-service",
      },
      { signal: controller.signal },
    );

    expect(post).toHaveBeenCalledWith(
      "/api/v0/code/dead-code/cross-repo",
      {
        consumer_repo_ids: ["repository:payments-api"],
        evidence_detail: "handles",
        exclude_decorated_with: ["deprecated"],
        language: "typescript",
        limit: 25,
        repo_id: "repository:checkout-service",
      },
      { signal: controller.signal },
    );
    expect(page.bucketCounts).toMatchObject({
      dead: 1,
      liveByConsumer: 1,
      suppressed: 1,
      unknown: 1,
    });
    expect(page.buckets.liveByConsumer[0]?.testOnlyConsumers).toBe(true);
    expect(page.buckets.unknown[0]?.hiddenConsumerEvidenceCount).toBe(1);
    expect(page.boundaryConsumerEvidenceCount).toBe(1);
    expect(page.consumerCoverage?.complete).toBe(false);
    expect(page.nextOffset).toBe(25);
    expect(page.hasMore).toBe(true);
  });

  it("loads dead-code investigation packets and enforces the 2000 offset bound", async () => {
    const post = vi.fn(async () => ({
      data: {
        bucket_counts: {
          ambiguous: 1,
          cleanup_ready: 1,
          suppressed: 0,
          suppressed_truncated: false,
        },
        candidate_buckets: {
          ambiguous: [
            {
              ambiguity_reasons: ["typescript_dead_code_precision_unvalidated"],
              classification: "ambiguous",
              entity_id: "fn:amb-1",
              file_path: "src/a.ts",
              language: "typescript",
              name: "ambFn",
              repo_id: "repository:checkout-service",
            },
          ],
          cleanup_ready: [
            {
              classification: "unused",
              docstring_clipped: true,
              docstring_total_bytes: 900,
              entity_id: "fn:cln-1",
              file_path: "internal/b.go",
              language: "go",
              name: "cleanFn",
              repo_id: "repository:ledger-service",
            },
          ],
          suppressed: [],
        },
        coverage: {
          active_candidates_seen: 2,
          content_coverage_available: true,
          file_count: 42,
          freshness_state: "content_index_available",
          scope_type: "repository",
        },
        exactness_blockers: { typescript: ["typescript_dead_code_precision_unvalidated"] },
        language_maturity: { go: "derived", typescript: "experimental" },
        limit: 25,
        next_offset: 2050, // exceeds 2000 investigation max offset -> clamped to null
        offset: 0,
        recommended_next_calls: [
          {
            arguments: { entity_id: "fn:cln-1" },
            reason: "Read exact source first.",
            tool: "get_entity_content",
          },
        ],
        root_policy: {
          framework_roots_from_parser_metadata: 3,
          generated_code_excluded: true,
          requires_source_before_cleanup_decision: true,
          tests_excluded: true,
        },
        truncated: true,
      },
      error: null,
      truth: {
        capability: "code_quality.dead_code",
        freshness: { state: "fresh" },
        level: "derived",
        profile: "production",
      },
    }));
    const client = { post } as unknown as EshuApiClient;

    const page = await loadDeadCodeInvestigation(client, { limit: 25, offset: 0 });

    expect(page.bucketCounts).toMatchObject({ ambiguous: 1, cleanupReady: 1, suppressed: 0 });
    expect(page.nextOffset).toBeNull();
    expect(page.hasMore).toBe(false);
    expect(page.coverage.fileCount).toBe(42);
    expect(page.recommendedNextCalls[0]?.tool).toBe("get_entity_content");
    expect(page.buckets.cleanupReady[0]?.docstringClipped).toBe(true);
  });

  it("throws EshuEnvelopeError when the server returns an error envelope", async () => {
    const post = vi.fn(async () => ({
      data: null,
      error: { code: "invalid_argument", message: "repo_id is required" },
      truth: null,
    }));
    const client = { post } as unknown as EshuApiClient;

    await expect(loadCrossRepoDeadCode(client, { limit: 25, repoId: "" })).rejects.toThrow(
      "invalid_argument: repo_id is required",
    );
    await expect(loadDeadCodeInvestigation(client, { limit: 25 })).rejects.toThrow(
      "invalid_argument: repo_id is required",
    );
  });
});
