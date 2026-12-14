// api/demoDeadCodeFixtures.test.ts
import { describe, expect, it } from "vitest";

import { demoDeadCodeResponse } from "./demoDeadCodeFixtures";
import { groupEvidenceHandles } from "./demoDeadCodeHandlers";

describe("demoDeadCodeFixtures", () => {
  it("supports paginated dead-code scan and Go-exact validation errors", () => {
    const page1 = demoDeadCodeResponse("/api/v0/code/dead-code", { limit: 4, offset: 0 });
    expect(page1?.ok).toBe(true);
    if (page1 && page1.ok) {
      const data = page1.data as {
        readonly next_offset: number | null;
        readonly results: readonly unknown[];
        readonly truncated: boolean;
      };
      expect(data.results).toHaveLength(4);
      expect(data.next_offset).toBe(4);
      expect(data.truncated).toBe(true);
    }

    const negOffset = demoDeadCodeResponse("/api/v0/code/dead-code", { limit: 10, offset: -1 });
    expect(negOffset).toMatchObject({ detail: "offset must be >= 0", ok: false });

    const highOffset = demoDeadCodeResponse("/api/v0/code/dead-code", { limit: 10, offset: 2500 });
    expect(highOffset).toMatchObject({ detail: "offset must be <= 2499", ok: false });

    const badLimit = demoDeadCodeResponse("/api/v0/code/dead-code", { limit: 0 });
    expect(badLimit).toMatchObject({ detail: "limit must be >= 1", ok: false });

    const badKind = demoDeadCodeResponse("/api/v0/code/dead-code", {
      candidate_kind: "UnknownKind",
      limit: 10,
    });
    expect(badKind).toMatchObject({ detail: "unsupported candidate_kind", ok: false });
  });

  it("supports cross-repo handles/full shaping and Go-exact validation errors", () => {
    const missingRepo = demoDeadCodeResponse("/api/v0/code/dead-code/cross-repo", { limit: 10 });
    expect(missingRepo).toMatchObject({ detail: "repo_id is required", ok: false });

    const badDetail = demoDeadCodeResponse("/api/v0/code/dead-code/cross-repo", {
      evidence_detail: "summary",
      limit: 10,
      repo_id: "repository:checkout-service",
    });
    expect(badDetail).toMatchObject({
      detail: 'invalid cross-repo dead-code evidence_detail: "summary" is not one of full, handles',
      ok: false,
    });

    const handles = demoDeadCodeResponse("/api/v0/code/dead-code/cross-repo", {
      evidence_detail: "handles",
      limit: 10,
      repo_id: "repository:checkout-service",
    });
    expect(handles?.ok).toBe(true);
    if (handles && handles.ok) {
      const data = handles.data as {
        readonly boundary_consumer_evidence_count: number;
        readonly evidence_detail: string;
        readonly evidence_detail_drilldown?: Record<string, string>;
      };
      expect(data.evidence_detail).toBe("handles");
      expect(data.boundary_consumer_evidence_count).toBeGreaterThan(0);
      expect(data.evidence_detail_drilldown?.full_rows).toContain("evidence_detail full");
    }
  });

  it("supports investigation packets and Go-exact 2000 offset bound", () => {
    const highOffset = demoDeadCodeResponse("/api/v0/code/dead-code/investigate", {
      limit: 10,
      offset: 2001,
    });
    expect(highOffset).toMatchObject({ detail: "offset must be <= 2000", ok: false });

    const res = demoDeadCodeResponse("/api/v0/code/dead-code/investigate", {
      limit: 5,
      offset: 0,
    });
    expect(res?.ok).toBe(true);
    if (res && res.ok) {
      const data = res.data as {
        readonly next_offset: number | null;
        readonly recommended_next_calls: readonly unknown[];
      };
      expect(data.next_offset).toBe(5);
      expect(data.recommended_next_calls.length).toBeGreaterThan(0);
    }
  });

  it("reports pre-cap group count, truncation flag, and confidence ordering when >5 handle groups exist", () => {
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
    const grouped = groupEvidenceHandles([
      ...evidence,
      { ...evidence[6]!, citation: "src/c6-dup.ts:20" },
    ]);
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
