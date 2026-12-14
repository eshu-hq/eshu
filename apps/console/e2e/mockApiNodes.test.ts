import type { Route } from "playwright";
import { describe, expect, it } from "vitest";

import { handleNodesRoute } from "./mockApiNodes.ts";

interface Fulfilled {
  readonly status: number;
  readonly body: {
    data: Record<string, unknown> | null;
    error: { code: string; message: string } | string | null;
    detail?: string;
    truth: { capability: string } | null;
  };
}

function fakeRoute(): { route: Route; fulfilled: Fulfilled[] } {
  const fulfilled: Fulfilled[] = [];
  const route = {
    fulfill: async (init: { status: number; body: string }) => {
      fulfilled.push({ status: init.status, body: JSON.parse(init.body) as Fulfilled["body"] });
    },
  } as unknown as Route;
  return { route, fulfilled };
}

async function serve(path: string, query = "", method = "GET") {
  const { route, fulfilled } = fakeRoute();
  const handled = await handleNodesRoute(route, path, method, new URLSearchParams(query));
  return { handled, response: fulfilled[0] };
}

describe("mockApiNodes wire fidelity", () => {
  it("serves kind counts with an empty list when no kind is selected", async () => {
    const res = await serve("/api/v0/graph/entities");
    expect(res.handled).toBe(true);
    expect(res.response?.status).toBe(200);
    expect(res.response?.body.data).toMatchObject({
      count: 0,
      truncated: false,
      next_offset: null,
    });
    expect((res.response?.body.data?.kinds as unknown[]).length).toBe(8);
    expect(res.response?.body.truth?.capability).toBe("platform_impact.context_overview");
  });

  it("pages one kind by limit/offset with an explicit last-page signal", async () => {
    const first = await serve("/api/v0/graph/entities", "kind=cloud_resources&limit=100");
    expect(first.response?.body.data).toMatchObject({
      count: 100,
      truncated: true,
      next_offset: 100,
    });
    const last = await serve("/api/v0/graph/entities", "kind=cloud_resources&limit=100&offset=200");
    expect(last.response?.body.data).toMatchObject({
      count: 30,
      truncated: false,
      next_offset: null,
    });
  });

  // The Go handlers answer bad input and unknown ids with
  // querycontract.WriteError: a plain {"error": StatusText, "detail": msg}
  // body, not an envelope.
  it("returns Go's plain WriteError body for bad input", async () => {
    const kind = await serve("/api/v0/graph/entities", "kind=bogus");
    expect(kind.response?.status).toBe(400);
    expect(kind.response?.body).toEqual({ error: "Bad Request", detail: "unsupported kind" });
    const limit = await serve("/api/v0/graph/entities", "kind=services&limit=500");
    expect(limit.response?.body).toEqual({
      error: "Bad Request",
      detail: "limit must be an integer in [1, 200]",
    });
  });

  it("serves entity context with the relationship cap and 404 for an unknown id", async () => {
    const ok = await serve("/api/v0/entities/workload%3Acheckout-service/context");
    expect(ok.response?.status).toBe(200);
    expect(ok.response?.body.data?.result_limits).toMatchObject({
      relationship_count: 63,
      truncated: true,
    });
    const missing = await serve("/api/v0/entities/workload%3Anope/context");
    expect(missing.response?.status).toBe(404);
    expect(missing.response?.body).toEqual({ error: "Not Found", detail: "entity not found" });
  });

  it("leaves non-GET methods and other routes to the rest of the mock", async () => {
    expect((await serve("/api/v0/graph/entities", "", "POST")).handled).toBe(false);
    expect((await serve("/api/v0/entities/resolve")).handled).toBe(false);
    expect((await serve("/api/v0/repositories")).handled).toBe(false);
  });
});
