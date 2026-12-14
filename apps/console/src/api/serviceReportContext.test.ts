import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "./client";
import {
  loadServiceReportContext,
  normalizeServiceReportContext,
  SERVICE_CONTEXT_PAGE_SIZE,
  SERVICE_CONTEXT_READ_LIMIT,
} from "./serviceReportContext";

function clientReturning(data: unknown, error: unknown = null) {
  const calls: { options: unknown; path: string }[] = [];
  const client = {
    get: vi.fn(async (path: string, options: unknown = {}) => {
      calls.push({ options, path });
      return { data, error, truth: null };
    }),
  } as unknown as EshuApiClient;
  return { calls, client };
}

describe("loadServiceReportContext", () => {
  it("applies server-side bounds and normalizes rows", async () => {
    const { calls, client } = clientReturning({
      environments: ["prod"],
      infrastructure: [{ kind: "terraform", name: "demo-infra", provider: "demo" }],
      name: "payments",
    });
    const context = await loadServiceReportContext(client, "payments");
    expect(calls).toHaveLength(1);
    expect(calls[0]?.path).toBe(
      "/api/v0/services/payments/context?downstream_read_limit=25&evidence_detail=handles",
    );
    expect(SERVICE_CONTEXT_READ_LIMIT).toBe(25);
    expect(SERVICE_CONTEXT_PAGE_SIZE).toBeGreaterThan(0);
    expect(context.error).toBeNull();
    expect(context.serviceName).toBe("payments");
    expect(context.environments).toEqual(["prod"]);
    expect(context.infrastructure).toHaveLength(1);
  });

  it("returns an explicit error without stale rows on envelope failure", async () => {
    const { client } = clientReturning(null, { code: "not_found", message: "missing" });
    const context = await loadServiceReportContext(client, "ghost");
    expect(context.error).toEqual({ code: "not_found", message: "missing" });
    expect(context.infrastructure).toEqual([]);
    expect(context.serviceName).toBe("ghost");
  });

  it("rejects an empty service name without a request", async () => {
    const { calls, client } = clientReturning({});
    const context = await loadServiceReportContext(client, "   ");
    expect(calls).toHaveLength(0);
    expect(context.error).not.toBeNull();
  });

  it("normalizes undefined responses to empty rows", () => {
    const context = normalizeServiceReportContext(undefined, "payments", null);
    expect(context.serviceName).toBe("payments");
    expect(context.cloudResources).toEqual([]);
  });
});
