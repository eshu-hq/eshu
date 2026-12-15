import type { Route } from "playwright";
import { describe, expect, it, vi } from "vitest";

import { handlePageRouteExt } from "./mockApiPagesExt.ts";

describe("mockApiPagesExt incident routes", () => {
  it.each([
    ["/api/v0/incidents?limit=50", "incidents"],
    ["/api/v0/incidents/services?limit=50", "services"],
    ["/api/v0/incidents/escalation-policies?limit=50", "escalation_policies"],
    ["/api/v0/incidents/oncall?limit=50", "schedules"],
  ])("returns a valid fleet envelope for %s containing %s", async (path, listKey) => {
    const fulfill = vi.fn(async (_response: { status: number; body: string }) => {});
    const route = { fulfill } as unknown as Route;

    const handled = await handlePageRouteExt(route, path, "GET");

    expect(handled).toBe(true);
    expect(fulfill).toHaveBeenCalledTimes(1);
    const arg = fulfill.mock.calls[0]?.[0];
    expect(arg).toBeDefined();
    expect(arg!.status).toBe(200);
    const parsed = JSON.parse(arg!.body) as { data: Record<string, unknown>; error: unknown };
    expect(parsed.error).toBeNull();
    expect(Array.isArray(parsed.data[listKey])).toBe(true);
  });

  it("retains the incident context envelope for /api/v0/incidents/:id/context", async () => {
    const fulfill = vi.fn(async (_response: { status: number; body: string }) => {});
    const route = { fulfill } as unknown as Route;

    const handled = await handlePageRouteExt(
      route,
      "/api/v0/incidents/INC-12345/context?provider=pagerduty",
      "GET",
    );

    expect(handled).toBe(true);
    expect(fulfill).toHaveBeenCalledTimes(1);
    const arg = fulfill.mock.calls[0]?.[0];
    expect(arg).toBeDefined();
    const parsed = JSON.parse(arg!.body) as { data: { incident_id: string }; error: unknown };
    expect(parsed.error).toBeNull();
    expect(parsed.data.incident_id).toBe("INC-12345");
  });
});
