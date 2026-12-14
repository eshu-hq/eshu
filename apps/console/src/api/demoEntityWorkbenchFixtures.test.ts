import { describe, expect, it } from "vitest";

import {
  DEMO_SHARED_SYMBOL,
  DEMO_SHARED_SYMBOL_COUNT,
  demoEntityContext,
  demoEntityResolve,
  ENTITY_CONTEXT_PATH,
} from "./demoEntityWorkbenchFixtures";
import { demoResponse } from "./demoRouter";
import { ENTITY_CONTEXT_ROUTE } from "./demoRouterSupport";

function data(result: ReturnType<typeof demoEntityResolve>): Record<string, unknown> {
  if (result.status !== 200) throw new Error(`expected 200, got ${result.status}`);
  return result.data as Record<string, unknown>;
}

describe("demoEntityResolve (Go resolve_page.go contract)", () => {
  it("pages the shared symbol 10 rows at a time with next_offset and lower-bound totals", () => {
    const first = data(demoEntityResolve({ name: DEMO_SHARED_SYMBOL, limit: 10 }));
    expect(first.count).toBe(10);
    expect(first.offset).toBe(0);
    expect(first.next_offset).toBe(10);
    expect(first.truncated).toBe(true);
    expect(first.pagination).toMatchObject({
      mode: "offset",
      total_count: 11,
      total_count_accuracy: "lower_bound",
      has_more: true,
      next_args: { offset: 10 },
    });

    const last = data(demoEntityResolve({ name: DEMO_SHARED_SYMBOL, limit: 10, offset: 30 }));
    expect(last.count).toBe(DEMO_SHARED_SYMBOL_COUNT - 30);
    expect(last.next_offset).toBeNull();
    expect(last.truncated).toBe(false);
    expect(last.pagination).toMatchObject({
      total_count: DEMO_SHARED_SYMBOL_COUNT,
      total_count_accuracy: "exact",
      has_more: false,
    });
    expect((last.pagination as Record<string, unknown>).next_args).toBeUndefined();
  });

  it("clamps limits like NormalizeResolveEntityLimit", () => {
    expect(data(demoEntityResolve({ name: DEMO_SHARED_SYMBOL, limit: 0 })).limit).toBe(10);
    expect(data(demoEntityResolve({ name: DEMO_SHARED_SYMBOL, limit: 500 })).limit).toBe(100);
  });

  it("answers Go's 400 messages for bad offsets, short names, graph-only types, and no name", () => {
    expect(demoEntityResolve({ name: DEMO_SHARED_SYMBOL, offset: -1 })).toMatchObject({
      status: 400,
      message: "offset must be >= 0",
    });
    expect(demoEntityResolve({ name: DEMO_SHARED_SYMBOL, offset: 200 })).toMatchObject({
      status: 400,
      message: "offset must be <= 199",
    });
    expect(demoEntityResolve({ name: "ab" })).toMatchObject({
      status: 400,
      message: "name-first lookup requires a name of at least 3 characters",
    });
    expect(demoEntityResolve({ name: "x", type: "repository" })).toMatchObject({
      status: 400,
      message: 'global entity type "repository" requires repo_id',
    });
    expect(demoEntityResolve({ name: "x", type: "function" })).toMatchObject({ status: 200 });
    expect(demoEntityResolve({ name: "  " })).toMatchObject({
      status: 400,
      message: "name is required",
    });
  });

  it("resolves the catalog workloads through the type filter", () => {
    const page = data(demoEntityResolve({ name: "checkout-service", type: "workload", limit: 1 }));
    expect(page.entities).toEqual([
      expect.objectContaining({ id: "workload:checkout-service", kind: "workload" }),
    ]);
  });
});

describe("demoEntityContext (Go context_limits.go contract)", () => {
  it("cuts workload relationships at 50 rows and keeps the exact pre-cut total", () => {
    const result = demoEntityContext("workload:checkout-service");
    if (result.status !== 200) throw new Error("expected 200");
    const body = result.data as Record<string, unknown>;
    expect((body.relationships as unknown[]).length).toBe(50);
    expect(body.result_limits).toMatchObject({
      limit: 50,
      relationship_count: 64,
      truncated: true,
    });
    expect(body.relationships_complete).toBeUndefined();
  });

  it("marks the first content definition as upstream-bounded", () => {
    const result = demoEntityContext("content-entity:demo-handle-request-01");
    if (result.status !== 200) throw new Error("expected 200");
    const body = result.data as Record<string, unknown>;
    expect(body.relationships_complete).toBe(false);
    expect(body.result_limits).toMatchObject({ relationship_count: 3, truncated: true });
  });

  it("answers 404 entity not found for an unknown id", () => {
    expect(demoEntityContext("content-entity:missing")).toMatchObject({
      status: 404,
      message: "entity not found",
    });
  });
});

describe("demo router wiring", () => {
  it("pins the router's context route to the fixture's path pattern", () => {
    expect(ENTITY_CONTEXT_ROUTE.source).toBe(ENTITY_CONTEXT_PATH.source);
  });

  it("serves resolve pages and envelope errors through demoResponse", async () => {
    const page = await demoResponse("/api/v0/entities/resolve", "POST", new URLSearchParams(), {
      name: DEMO_SHARED_SYMBOL,
      limit: 10,
      offset: 10,
    });
    expect(page).toMatchObject({ data: { offset: 10, next_offset: 20 } });
    const missing = await demoResponse(
      "/api/v0/entities/content-entity%3Amissing/context",
      "GET",
      new URLSearchParams(),
      undefined,
    );
    expect(missing).toMatchObject({ error: { code: "not_found", message: "entity not found" } });
  });
});
