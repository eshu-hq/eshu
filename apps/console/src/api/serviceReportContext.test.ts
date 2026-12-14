import { describe, expect, it, vi } from "vitest";

import { EshuApiHttpError, type EshuApiClient } from "./client";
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
  it("applies server-side bounds and normalizes deployment_overview.environments and result_limits", async () => {
    const { calls, client } = clientReturning({
      deployment_overview: { environments: ["prod", "staging"] },
      infrastructure: [{ kind: "terraform", name: "demo-infra", provider: "demo" }],
      limitations: ["graph read truncated"],
      name: "payments",
      partial_reasons: ["infrastructure_read_degraded"],
      result_limits: {
        cloud_resource_count: 12,
        cloud_resources_truncated: false,
        infrastructure_count: 87,
        infrastructure_truncated: true,
      },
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
    expect(context.environments).toEqual(["prod", "staging"]);
    expect(context.infrastructure).toHaveLength(1);
    expect(context.partialReasons).toEqual(["infrastructure_read_degraded"]);
    expect(context.limitations).toEqual(["graph read truncated"]);
    expect(context.resultLimits.infrastructureCount).toBe(87);
    expect(context.resultLimits.infrastructureTruncated).toBe(true);
  });

  it("preserves typed HTTP error codes on thrown EshuApiHttpError and envelope errors", async () => {
    const { client } = clientReturning(null, { code: "not_found", message: "missing" });
    const context = await loadServiceReportContext(client, "ghost");
    expect(context.error).toEqual({ code: "not_found", message: "missing" });
    expect(context.infrastructure).toEqual([]);
    expect(context.serviceName).toBe("ghost");

    const throwingClient = {
      get: vi.fn(async () => {
        throw new EshuApiHttpError(409, { code: "ambiguous", message: "multiple services match" });
      }),
    } as unknown as EshuApiClient;
    const ambiguous = await loadServiceReportContext(throwingClient, "api");
    expect(ambiguous.error).toEqual({ code: "ambiguous", message: "multiple services match" });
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
