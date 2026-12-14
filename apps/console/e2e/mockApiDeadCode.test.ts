// e2e/mockApiDeadCode.test.ts
import { describe, expect, it } from "vitest";

import {
  buildCrossRepoDeadCodeResponse,
  buildDeadCodeInvestigationResponse,
  buildDeadCodeScanResponse,
} from "./mockApiDeadCode.ts";
import { shapeHandles } from "./mockApiDeadCodeCrossRepo.ts";

describe("mockApiDeadCode", () => {
  it("builds paginated scan responses and enforces Go-exact validation errors", () => {
    const page = buildDeadCodeScanResponse({ limit: 3, offset: 0 });
    expect(page.status).toBe(200);
    if (page.status === 200) {
      const data = page.data as {
        readonly next_offset: number | null;
        readonly results: readonly unknown[];
      };
      expect(data.results).toHaveLength(3);
      expect(data.next_offset).toBe(3);
    }

    expect(buildDeadCodeScanResponse({ offset: -1 })).toMatchObject({
      error: "offset must be >= 0",
      status: 400,
    });
    expect(buildDeadCodeScanResponse({ offset: 2500 })).toMatchObject({
      error: "offset must be <= 2499",
      status: 400,
    });
    expect(buildDeadCodeScanResponse({ candidate_kind: "Bogus" })).toMatchObject({
      error: "unsupported candidate_kind",
      status: 400,
    });
  });

  it("builds cross-repo responses and enforces repo_id and evidence_detail contracts", () => {
    expect(buildCrossRepoDeadCodeResponse({ limit: 10 })).toMatchObject({
      error: "repo_id is required",
      status: 400,
    });
    expect(
      buildCrossRepoDeadCodeResponse({
        evidence_detail: "compact",
        repo_id: "repository:checkout-service",
      }),
    ).toMatchObject({
      error: 'invalid cross-repo dead-code evidence_detail: "compact" is not one of full, handles',
      status: 400,
    });

    const ok = buildCrossRepoDeadCodeResponse({
      evidence_detail: "handles",
      limit: 10,
      repo_id: "repository:checkout-service",
    });
    expect(ok.status).toBe(200);
  });

  it("builds investigation responses and enforces the 2000 max offset", () => {
    expect(buildDeadCodeInvestigationResponse({ offset: 2001 })).toMatchObject({
      error: "offset must be <= 2000",
      status: 400,
    });
    const ok = buildDeadCodeInvestigationResponse({ limit: 4, offset: 0 });
    expect(ok.status).toBe(200);
  });

  it("caps grouped cross-repo handles at 5 sorted by confidence while reporting total pre-cap group count", () => {
    const evidence = Array.from({ length: 7 }, (_, idx) => ({
      ambiguous: false,
      citation: `src/c${idx}.ts:10`,
      confidence: (idx + 1) * 0.1,
      confidence_label: idx >= 4 ? "high" : "medium",
      consumer_entity_id: `entity:c${idx}`,
      consumer_repo_id: `repository:consumer-${idx}`,
      consumer_repo_name: `consumer-${idx}`,
      depth: 1,
      evidence_family: "code_call",
      generation_id: "gen-1",
      generation_status: "active",
      observed_at: "2026-01-01T00:00:00Z",
      relationship_type: "CALLS",
      resolution_method: "static_import",
    }));
    const grouped = shapeHandles([...evidence, { ...evidence[6]!, citation: "src/c6-dup.ts:20" }]);
    expect(grouped.totalGroups).toBe(7);
    expect(grouped.truncated).toBe(true);
    expect(grouped.items).toHaveLength(5);
    expect(grouped.items[0]).toMatchObject({
      consumer_repo_id: "repository:consumer-6",
      item_count: 2,
    });
    expect(grouped.items[4]).toMatchObject({
      consumer_repo_id: "repository:consumer-2",
      item_count: 1,
    });
  });
});
