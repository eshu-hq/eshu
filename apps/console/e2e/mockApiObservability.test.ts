import type { Route } from "playwright";
import { describe, expect, it, vi } from "vitest";

import { handlePageRoute } from "./mockApiPages.ts";

describe("mockApiPages observability routes", () => {
  it.each([
    ["/api/v0/observability/dashboards", "dashboards"],
    ["/api/v0/observability/rules", "rules"],
    ["/api/v0/observability/signals", "signals"],
    ["/api/v0/observability/coverage/correlations", "correlations"],
  ])("returns a valid envelope for %s containing %s", async (path, listKey) => {
    const fulfill = vi.fn(async (_response: { status: number; body: string }) => {});
    const route = { fulfill } as unknown as Route;

    const handled = await handlePageRoute(route, path, "GET", new URLSearchParams());

    expect(handled).toBe(true);
    expect(fulfill).toHaveBeenCalledTimes(1);
    const arg = fulfill.mock.calls[0]?.[0];
    expect(arg).toBeDefined();
    expect(arg!.status).toBe(200);
    const parsed = JSON.parse(arg!.body) as { data: Record<string, unknown>; error: unknown };
    expect(parsed.error).toBeNull();
    expect(Array.isArray(parsed.data[listKey])).toBe(true);
  });
});
