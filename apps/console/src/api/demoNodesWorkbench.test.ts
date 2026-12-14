import { describe, expect, it } from "vitest";

import {
  DEMO_BUSY_NODE_ID,
  isNodesWorkbenchPath,
  nodesWorkbenchResponse,
} from "./demoNodesWorkbench";
import { NODES_WORKBENCH_PATH } from "./demoRouter";

function inventory(query: string) {
  return nodesWorkbenchResponse("/api/v0/graph/entities", new URLSearchParams(query));
}

function ok(query: string): Record<string, unknown> {
  const result = inventory(query);
  if (result?.status !== 200) throw new Error(`expected 200 for ${query}`);
  return result.data as Record<string, unknown>;
}

describe("demoNodesWorkbench inventory wire fidelity", () => {
  it("returns kind counts and an empty list when no kind is selected", () => {
    const data = ok("");
    expect(data["entities"]).toEqual([]);
    expect(data["count"]).toBe(0);
    expect(data["truncated"]).toBe(false);
    expect(data["next_offset"]).toBeNull();
    expect(data).not.toHaveProperty("kind");
    expect((data["kinds"] as unknown[]).length).toBe(8);
  });

  it("pages one kind by limit/offset with next_offset on every non-last page", () => {
    const first = ok("kind=services&limit=50&offset=0");
    expect(first).toMatchObject({
      kind: "services",
      count: 50,
      limit: 50,
      offset: 0,
      truncated: true,
      next_offset: 50,
    });
    const last = ok("kind=services&limit=50&offset=100");
    expect(last).toMatchObject({ count: 20, truncated: false, next_offset: null });
    expect(first["pagination"]).toMatchObject({
      has_more: true,
      total_count_accuracy: "lower_bound",
    });
    expect(last["pagination"]).toMatchObject({ has_more: false, total_count_accuracy: "exact" });
  });

  // Mirrors pagination.OffsetLowerBound (go/internal/query/pagination): the
  // four switch branches and calcTotalPages = ceil(total/limit), 0 when empty.
  it("matches Go OffsetLowerBound pagination metadata on every branch", () => {
    expect(ok("kind=services&limit=50&offset=0")["pagination"]).toEqual({
      mode: "offset",
      returned: 50,
      limit: 50,
      total_count: 51,
      total_count_accuracy: "lower_bound",
      total_pages: 2,
      current_page: 1,
      has_more: true,
      next_args: { offset: 50 },
    });
    // Multi-page last page: exact total and exact page count.
    expect(ok("kind=services&limit=50&offset=100")["pagination"]).toEqual({
      mode: "offset",
      returned: 20,
      limit: 50,
      total_count: 120,
      total_count_accuracy: "exact",
      total_pages: 3,
      current_page: 3,
      has_more: false,
    });
    // Past-end offset: no rows, so the total is unknown (lower bound 0).
    expect(ok("kind=services&limit=50&offset=500")["pagination"]).toEqual({
      mode: "offset",
      returned: 0,
      limit: 50,
      total_count: 0,
      total_count_accuracy: "lower_bound",
      total_pages: 0,
      current_page: 11,
      has_more: false,
    });
    // Empty first page (no kind selected): exact zero, zero pages.
    expect(ok("")["pagination"]).toMatchObject({
      returned: 0,
      total_count: 0,
      total_count_accuracy: "exact",
      total_pages: 0,
      current_page: 1,
      has_more: false,
    });
    expect(ok("kind=services&q=no-such-node")["pagination"]).toMatchObject({
      total_count: 0,
      total_count_accuracy: "exact",
      total_pages: 0,
    });
  });

  it("filters by a case-insensitive name substring only within the selected kind", () => {
    const data = ok("kind=services&q=PAYMENTS");
    const rows = data["entities"] as { name: string }[];
    expect(rows.map((row) => row.name)).toEqual(["payments-api"]);
    expect(ok("q=payments")["entities"]).toEqual([]);
  });

  it("orders rows by name and carries id, kind, and account", () => {
    const rows = ok("kind=services&limit=3")["entities"] as Record<string, string>[];
    const names = rows.map((row) => row.name);
    expect(names).toEqual([...names].sort());
    expect(rows[0]).toMatchObject({ kind: "services" });
    expect(rows[0]?.["id"]).toMatch(/^workload:/);
  });

  it("answers the Go validation messages in Go's check order", () => {
    expect(inventory("kind=bogus&limit=0")).toMatchObject({
      status: 400,
      message: "unsupported kind",
    });
    expect(inventory("kind=services&limit=0")).toMatchObject({
      status: 400,
      message: "limit must be an integer in [1, 200]",
    });
    expect(inventory("kind=services&limit=201")).toMatchObject({ status: 400 });
    expect(inventory("kind=services&limit=abc")).toMatchObject({ status: 400 });
    expect(inventory("kind=services&offset=-1")).toMatchObject({
      status: 400,
      message: "offset must be a non-negative integer",
    });
    expect(inventory("kind=services&limit=200&offset=0")).toMatchObject({ status: 200 });
  });
});

describe("demoNodesWorkbench entity context wire fidelity", () => {
  function context(id: string) {
    return nodesWorkbenchResponse(
      `/api/v0/entities/${encodeURIComponent(id)}/context`,
      new URLSearchParams(),
    );
  }

  it("caps relationships at 50 and discloses the uncapped count", () => {
    const result = context(DEMO_BUSY_NODE_ID);
    expect(result?.status).toBe(200);
    const data = (result as { data: Record<string, unknown> }).data;
    expect((data["relationships"] as unknown[]).length).toBe(50);
    expect(data["result_limits"]).toMatchObject({
      limit: 50,
      relationship_count: 63,
      truncated: true,
    });
    expect(data["partial_reasons"]).toEqual([]);
  });

  it("returns a small uncapped context for an ordinary node", () => {
    const result = context("workload:payments-api");
    const data = (result as { data: Record<string, unknown> }).data;
    expect(data["result_limits"]).toMatchObject({ relationship_count: 3, truncated: false });
    expect(data["name"]).toBe("payments-api");
  });

  it("answers 404 entity not found for an unknown id", () => {
    expect(context("workload:does-not-exist")).toMatchObject({
      status: 404,
      message: "entity not found",
    });
  });

  it("only claims the /nodes paths, matching the router's own guard", () => {
    for (const path of ["/api/v0/graph/entities", "/api/v0/entities/workload%3Aa/context"]) {
      expect(isNodesWorkbenchPath(path)).toBe(true);
      expect(NODES_WORKBENCH_PATH.test(path)).toBe(true);
    }
    for (const path of ["/api/v0/entities/resolve", "/api/v0/repositories", "/api/v0/graph"]) {
      expect(isNodesWorkbenchPath(path)).toBe(false);
      expect(NODES_WORKBENCH_PATH.test(path)).toBe(false);
    }
  });

  it("uses only synthetic names and accounts", () => {
    const blob = JSON.stringify(
      ["services", "cloud_resources", "identity_iam"].map((kind) => ok(`kind=${kind}&limit=200`)),
    );
    expect(blob).not.toMatch(/@[a-z]{3}\//);
    expect(blob).not.toMatch(/\b\d{12}\b/);
  });
});
