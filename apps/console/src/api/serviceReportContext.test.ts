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
  it("applies server-side bounds and normalizes Go result_limits, deployment_overview, and handle aliases", async () => {
    const { calls, client } = clientReturning({
      cloud_resources: [
        { environment: "prod", kind: "ecs_service", name: "pay-svc", provider: "aws" },
      ],
      dependents_truncated: true,
      deployment_overview: { cloud_resource_count: 1, environments: ["prod", "staging"] },
      infrastructure: [{ kind: "terraform", name: "demo-infra", provider: "demo" }],
      limitations: ["infrastructure_rows_truncated"],
      name: "payments",
      partial_reasons: ["infrastructure_rows_truncated"],
      result_limits: {
        dependent_count: 40,
        downstream_read_limit: 25,
        downstream_render_limit: 50,
        infrastructure_count: 87,
        limit: 50,
        truncated: true,
      },
    });
    const context = await loadServiceReportContext(client, "workload:payments");
    expect(calls).toHaveLength(1);
    expect(calls[0]?.path).toBe(
      "/api/v0/services/workload%3Apayments/context?downstream_read_limit=25&evidence_detail=handles",
    );
    expect(SERVICE_CONTEXT_READ_LIMIT).toBe(25);
    expect(SERVICE_CONTEXT_PAGE_SIZE).toBeGreaterThan(0);
    expect(context.error).toBeNull();
    expect(context.requestedServiceName).toBe("workload:payments");
    expect(context.serviceName).toBe("payments");
    expect(context.environments).toEqual(["prod", "staging"]);
    expect(context.infrastructure).toHaveLength(1);
    expect(context.partialReasons).toEqual(["infrastructure_rows_truncated"]);
    expect(context.limitations).toEqual(["infrastructure_rows_truncated"]);
    expect(context.resultLimits.infrastructureCount).toBe(87);
    expect(context.resultLimits.infrastructureTruncated).toBe(true);
    expect(context.resultLimits.cloudResourceCount).toBe(1);
    expect(context.resultLimits.dependentsCount).toBe(40);
    expect(context.resultLimits.dependentsTruncated).toBe(true);
    expect(context.resultLimits.truncated).toBe(true);
    // Non-count limit parameters must not pollute counts.
    expect(context.counts).toEqual({ dependent_count: 40, infrastructure_count: 87 });
  });

  it("does not mark materialized cloud_resources truncated when only uncorrelated_cloud_resources_truncated is set", () => {
    const context = normalizeServiceReportContext(
      {
        cloud_resources: [],
        name: "payments",
        uncorrelated_cloud_resources_truncated: true,
      },
      "payments",
      null,
    );
    expect(context.cloudResources).toEqual([]);
    expect(context.resultLimits.cloudResourceCount).toBeNull();
    expect(context.resultLimits.truncated).toBe(false);
  });

  it("preserves typed HTTP error codes on thrown EshuApiHttpError, bodyless 404/403, envelope errors, and rethrows AbortError", async () => {
    const { client } = clientReturning(null, { code: "not_found", message: "missing" });
    const context = await loadServiceReportContext(client, "ghost");
    expect(context.error).toEqual({ code: "not_found", message: "missing" });
    expect(context.infrastructure).toEqual([]);
    expect(context.requestedServiceName).toBe("ghost");
    expect(context.serviceName).toBe("ghost");

    const throwingClient = {
      get: vi.fn(async () => {
        throw new EshuApiHttpError(409, { code: "ambiguous", message: "multiple services match" });
      }),
    } as unknown as EshuApiClient;
    const ambiguous = await loadServiceReportContext(throwingClient, "api");
    expect(ambiguous.error).toEqual({ code: "ambiguous", message: "multiple services match" });

    const bodyless404 = {
      get: vi.fn(async () => {
        throw new EshuApiHttpError(404, null);
      }),
    } as unknown as EshuApiClient;
    expect((await loadServiceReportContext(bodyless404, "missing")).error).toMatchObject({
      code: "not_found",
    });

    const bodyless403 = {
      get: vi.fn(async () => {
        throw new EshuApiHttpError(403, null);
      }),
    } as unknown as EshuApiClient;
    expect((await loadServiceReportContext(bodyless403, "secret")).error).toMatchObject({
      code: "forbidden",
    });

    const controller = new AbortController();
    const abortingClient = {
      get: vi.fn(async () => {
        controller.abort();
        throw new DOMException("aborted", "AbortError");
      }),
    } as unknown as EshuApiClient;
    await expect(
      loadServiceReportContext(abortingClient, "payments", controller.signal),
    ).rejects.toThrow("aborted");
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
