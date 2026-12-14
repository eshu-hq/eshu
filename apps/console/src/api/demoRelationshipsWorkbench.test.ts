// api/demoRelationshipsWorkbench.test.ts
// Wire-contract tests pinning demoRelationshipsWorkbench.ts to Go's exact
// POST /api/v0/relationships/catalog and POST /api/v0/relationships/edges
// validation, pagination, and cursor semantics (#12817).

import { describe, expect, it } from "vitest";

import {
  isRelationshipsWorkbenchPath,
  relationshipsWorkbenchResponse,
} from "./demoRelationshipsWorkbench";

describe("demoRelationshipsWorkbench", () => {
  it("matches only the two relationships workbench paths", () => {
    expect(isRelationshipsWorkbenchPath("/api/v0/relationships/catalog")).toBe(true);
    expect(isRelationshipsWorkbenchPath("/api/v0/relationships/edges")).toBe(true);
    expect(isRelationshipsWorkbenchPath("/api/v0/repositories")).toBe(false);
  });

  describe("POST /api/v0/relationships/catalog", () => {
    it("returns all canonical verbs on default page with exact offset pagination metadata", () => {
      const res = relationshipsWorkbenchResponse("/api/v0/relationships/catalog", {});
      expect(res?.status).toBe(200);
      if (!res || res.status !== 200) return;

      const data = res.data as Record<string, unknown>;
      const verbs = data.verbs as Array<Record<string, unknown>>;
      expect(verbs.length).toBe(23);
      expect(data.verb_count).toBe(23);
      expect(data.layer_count).toBe(6);
      expect(data.truncated).toBe(false);
      expect(data.next_offset).toBeUndefined();
      expect(data.pagination).toMatchObject({
        current_page: 1,
        has_more: false,
        limit: 100,
        mode: "offset",
        returned: 23,
        total_count: 23,
        total_count_accuracy: "exact",
        total_pages: 1,
      });
    });

    it("pages verbs deterministically across multiple offset hops and omits next_offset on terminal page", () => {
      const seen = new Set<string>();
      let offset = 0;
      let pages = 0;
      for (;;) {
        const res = relationshipsWorkbenchResponse("/api/v0/relationships/catalog", {
          limit: 8,
          offset,
        });
        expect(res?.status).toBe(200);
        if (!res || res.status !== 200) break;
        const data = res.data as Record<string, unknown>;
        const verbs = data.verbs as Array<{ verb: string }>;
        for (const v of verbs) {
          expect(seen.has(v.verb)).toBe(false);
          seen.add(v.verb);
        }
        pages += 1;
        if (!data.truncated) {
          expect(data.next_offset).toBeUndefined();
          break;
        }
        expect(typeof data.next_offset).toBe("number");
        offset = data.next_offset as number;
      }
      expect(pages).toBe(3);
      expect(seen.size).toBe(23);
    });

    it("rejects out-of-range limit/offset and unknown fields with Go error messages", () => {
      expect(
        relationshipsWorkbenchResponse("/api/v0/relationships/catalog", { limit: 0 }),
      ).toMatchObject({ message: "limit must be between 1 and 200", status: 400 });

      expect(
        relationshipsWorkbenchResponse("/api/v0/relationships/catalog", { limit: 201 }),
      ).toMatchObject({ message: "limit must be between 1 and 200", status: 400 });

      expect(
        relationshipsWorkbenchResponse("/api/v0/relationships/catalog", { offset: -1 }),
      ).toMatchObject({ message: "offset must be between 0 and 10000", status: 400 });

      expect(
        relationshipsWorkbenchResponse("/api/v0/relationships/catalog", { offset: 10001 }),
      ).toMatchObject({ message: "offset must be between 0 and 10000", status: 400 });

      expect(
        relationshipsWorkbenchResponse("/api/v0/relationships/catalog", { bogus: true }),
      ).toMatchObject({ message: 'invalid JSON: json: unknown field "bogus"', status: 400 });

      const badFloat = relationshipsWorkbenchResponse("/api/v0/relationships/catalog", {
        limit: 2.5,
      });
      expect(badFloat?.status).toBe(400);
      if (badFloat?.status === 400) {
        expect(badFloat.message).toMatch(/^invalid JSON: json: cannot unmarshal/);
      }

      const badArray = relationshipsWorkbenchResponse("/api/v0/relationships/catalog", []);
      expect(badArray?.status).toBe(400);
      if (badArray?.status === 400) {
        expect(badArray.message).toMatch(/^invalid JSON: json: cannot unmarshal array/);
      }
    });
  });

  describe("POST /api/v0/relationships/edges", () => {
    it("enforces Go validation for verb, source_tool, unknown fields, and cursor tokens", () => {
      expect(relationshipsWorkbenchResponse("/api/v0/relationships/edges", {})).toMatchObject({
        message: "verb is required",
        status: 400,
      });

      expect(
        relationshipsWorkbenchResponse("/api/v0/relationships/edges", { verb: "NOT_A_VERB" }),
      ).toMatchObject({ message: "unknown relationship verb", status: 400 });

      expect(
        relationshipsWorkbenchResponse("/api/v0/relationships/edges", {
          source_tool: "invalid_tool",
          verb: "DEPENDS_ON",
        }),
      ).toMatchObject({ message: "unknown source_tool", status: 400 });

      expect(relationshipsWorkbenchResponse("/api/v0/relationships/edges", null)).toMatchObject({
        message: "invalid JSON: EOF",
        status: 400,
      });

      const badVerbType = relationshipsWorkbenchResponse("/api/v0/relationships/edges", {
        verb: 5,
      });
      expect(badVerbType?.status).toBe(400);
      if (badVerbType?.status === 400) {
        expect(badVerbType.message).toMatch(/^invalid JSON: json: cannot unmarshal number/);
      }

      expect(
        relationshipsWorkbenchResponse("/api/v0/relationships/edges", {
          extra: 1,
          verb: "IMPORTS",
        }),
      ).toMatchObject({ message: 'invalid JSON: json: unknown field "extra"', status: 400 });

      expect(
        relationshipsWorkbenchResponse("/api/v0/relationships/edges", {
          cursor: "not-a-valid-cursor",
          verb: "IMPORTS",
        }),
      ).toMatchObject({
        message: "cursor is invalid or does not match query filters; restart paging without it",
        status: 400,
      });
    });

    it("short-circuits source_tool on unstamped verbs to an exact empty slice", () => {
      const res = relationshipsWorkbenchResponse("/api/v0/relationships/edges", {
        source_tool: "terraform",
        verb: "IMPORTS",
      });
      expect(res?.status).toBe(200);
      if (!res || res.status !== 200) return;

      const data = res.data as Record<string, unknown>;
      expect(data.edges).toEqual([]);
      expect(data.truncated).toBe(false);
      expect(data.has_more).toBe(false);
      expect(data.next_cursor).toBeUndefined();
      expect(data.pagination).toMatchObject({
        has_more: false,
        mode: "cursor",
        returned: 0,
        total_count: 0,
        total_count_accuracy: "exact",
      });
    });

    it("traverses multiple keyset pages without duplicates and rejects filter-mismatched cursors", () => {
      const seen = new Set<string>();
      let cursor: string | undefined;
      let page1Cursor = "";
      let pages = 0;

      for (;;) {
        const res = relationshipsWorkbenchResponse("/api/v0/relationships/edges", {
          ...(cursor ? { cursor } : {}),
          limit: 20,
          source_tool: "terraform",
          verb: "DEPENDS_ON",
        });
        expect(res?.status).toBe(200);
        if (!res || res.status !== 200) break;

        const data = res.data as Record<string, unknown>;
        const edges = data.edges as Array<{
          source_id: string;
          source_tool?: string;
          target_id: string;
        }>;
        for (const edge of edges) {
          expect(edge.source_tool).toBe("terraform");
          const key = `${edge.source_id}->${edge.target_id}`;
          expect(seen.has(key)).toBe(false);
          seen.add(key);
        }
        pages += 1;
        if (pages === 1 && typeof data.next_cursor === "string") {
          page1Cursor = data.next_cursor;
        }
        if (!data.has_more) {
          expect(data.next_cursor).toBeUndefined();
          break;
        }
        cursor = data.next_cursor as string;
      }

      expect(pages).toBeGreaterThanOrEqual(2);
      expect(seen.size).toBe(24);
      expect(page1Cursor).not.toBe("");

      // Replaying page1Cursor with a different source_tool or verb must 400.
      expect(
        relationshipsWorkbenchResponse("/api/v0/relationships/edges", {
          cursor: page1Cursor,
          source_tool: "helm",
          verb: "DEPENDS_ON",
        }),
      ).toMatchObject({
        message: "cursor is invalid or does not match query filters; restart paging without it",
        status: 400,
      });

      expect(
        relationshipsWorkbenchResponse("/api/v0/relationships/edges", {
          cursor: page1Cursor,
          source_tool: "terraform",
          verb: "DEPLOYS_FROM",
        }),
      ).toMatchObject({
        message: "cursor is invalid or does not match query filters; restart paging without it",
        status: 400,
      });
    });

    it("preserves mixed-case AWS_lambda_function_uses_image verb casing in response echo", () => {
      const res = relationshipsWorkbenchResponse("/api/v0/relationships/edges", {
        limit: 5,
        verb: "aws_lambda_function_uses_image",
      });
      expect(res?.status).toBe(200);
      if (!res || res.status !== 200) return;
      expect((res.data as Record<string, unknown>).verb).toBe("AWS_lambda_function_uses_image");
    });
  });
});
