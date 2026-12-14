// e2e/mockApiEntityWorkbench.test.ts
import type { Route } from "playwright";
import { describe, expect, it } from "vitest";

import { handleEntityWorkbenchRoute } from "./mockApiEntityWorkbench.ts";

function fakeRoute(body?: unknown): {
  route: Route;
  fulfilled: { status: number; body: string }[];
} {
  const fulfilled: { status: number; body: string }[] = [];
  const route = {
    fulfill: async (init: { status: number; body: string }) => {
      fulfilled.push(init);
    },
    request: () => ({
      postDataJSON: () => {
        if (body === undefined) throw new Error("no body");
        return body;
      },
    }),
  } as unknown as Route;
  return { fulfilled, route };
}

describe("mockApiEntityWorkbench", () => {
  it("pages POST /entities/resolve with Go's next_offset in an envelope", async () => {
    const { fulfilled, route } = fakeRoute({ name: "handleRequest", limit: 10, offset: 10 });
    expect(await handleEntityWorkbenchRoute(route, "/api/v0/entities/resolve", "POST")).toBe(true);
    expect(fulfilled[0]?.status).toBe(200);
    const body = JSON.parse(fulfilled[0]?.body ?? "{}");
    expect(body.error).toBeNull();
    expect(body.data).toMatchObject({ count: 10, offset: 10, next_offset: 20, truncated: true });
  });

  it("keeps the catalog workload resolution other page tests rely on", async () => {
    const { fulfilled, route } = fakeRoute({
      name: "checkout-service",
      limit: 1,
      type: "workload",
    });
    await handleEntityWorkbenchRoute(route, "/api/v0/entities/resolve", "POST");
    const body = JSON.parse(fulfilled[0]?.body ?? "{}");
    expect(body.data.entities).toEqual([
      expect.objectContaining({ id: "workload:checkout-service", name: "checkout-service" }),
    ]);
  });

  it("answers a bad offset with Go's plain WriteError 400 shape", async () => {
    const { fulfilled, route } = fakeRoute({ name: "handleRequest", offset: 250 });
    await handleEntityWorkbenchRoute(route, "/api/v0/entities/resolve", "POST");
    expect(fulfilled[0]?.status).toBe(400);
    expect(JSON.parse(fulfilled[0]?.body ?? "{}")).toEqual({
      error: "Bad Request",
      detail: "offset must be <= 199",
    });
  });

  it("serves the capped workload context and a 404 for an unknown entity", async () => {
    const capped = fakeRoute();
    await handleEntityWorkbenchRoute(
      capped.route,
      "/api/v0/entities/workload%3Acheckout-service/context",
      "GET",
    );
    const body = JSON.parse(capped.fulfilled[0]?.body ?? "{}");
    expect(body.data.relationships).toHaveLength(50);
    expect(body.data.result_limits).toMatchObject({ relationship_count: 64, truncated: true });

    const missing = fakeRoute();
    await handleEntityWorkbenchRoute(
      missing.route,
      "/api/v0/entities/content-entity%3Amissing/context",
      "GET",
    );
    expect(missing.fulfilled[0]?.status).toBe(404);
    expect(JSON.parse(missing.fulfilled[0]?.body ?? "{}")).toEqual({
      error: "Not Found",
      detail: "entity not found",
    });
  });

  it("leaves unrelated routes to other handlers", async () => {
    const { route } = fakeRoute();
    expect(await handleEntityWorkbenchRoute(route, "/api/v0/entities/resolve", "GET")).toBe(false);
    expect(
      await handleEntityWorkbenchRoute(route, "/api/v0/services/checkout-service/context", "GET"),
    ).toBe(false);
  });
});
