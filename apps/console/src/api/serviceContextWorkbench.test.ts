import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "./client";
import { demoServiceContext } from "./demoServiceStoryFixtures";
import {
  loadServiceContextWorkbench,
  normalizeServiceContext,
  SERVICE_CONTEXT_SERVER_ROW_CAP,
} from "./serviceContextWorkbench";

const truth = {
  capability: "service.context.read",
  freshness: { state: "fresh" },
  level: "exact",
  profile: "local_authoritative",
} as const;

function clientReturning(response: unknown): {
  client: EshuApiClient;
  get: ReturnType<typeof vi.fn>;
} {
  const get = vi.fn(async () => response);
  return { client: { get } as unknown as EshuApiClient, get };
}

describe("loadServiceContextWorkbench", () => {
  it("reads the context route with the abort signal and no paging parameters", async () => {
    const { client, get } = clientReturning({
      data: demoServiceContext("checkout-service").data,
      error: null,
      truth,
    });
    const controller = new AbortController();

    const result = await loadServiceContextWorkbench(client, " checkout-service ", {
      signal: controller.signal,
    });

    expect(get).toHaveBeenCalledWith("/api/v0/services/checkout-service/context", {
      signal: controller.signal,
    });
    const path = String(get.mock.calls[0]?.[0]);
    expect(path).not.toMatch(/limit|offset|cursor/);
    expect(result.serviceName).toBe("checkout-service");
    expect(result.truth).toEqual(truth);
  });

  it("percent-encodes the service name in the path", async () => {
    const { client, get } = clientReturning({ data: {}, error: null, truth: null });
    await loadServiceContextWorkbench(client, "team/svc name");
    expect(get.mock.calls[0]?.[0]).toBe("/api/v0/services/team%2Fsvc%20name/context");
  });

  it("throws the envelope error so the resource hook clears stale rows", async () => {
    const { client } = clientReturning({
      data: null,
      error: { code: "not_found", message: "service not found" },
      truth: null,
    });
    await expect(loadServiceContextWorkbench(client, "ghost")).rejects.toThrow(
      "not_found: service not found",
    );
  });

  it("throws when the route returns no data and no error", async () => {
    const { client } = clientReturning({ data: null, error: null, truth: null });
    await expect(loadServiceContextWorkbench(client, "ghost")).rejects.toThrow(/no data/);
  });
});

describe("normalizeServiceContext", () => {
  it("reports the server row cap, pre-cut totals, and cut reasons for the large fixture", () => {
    const ctx = normalizeServiceContext(
      "checkout-service",
      demoServiceContext("checkout-service").data,
      truth,
    );
    expect(ctx.serverRowCap).toBe(SERVICE_CONTEXT_SERVER_ROW_CAP);
    expect(ctx.rows.instances).toHaveLength(50);
    expect(ctx.counts.instances).toBe(55);
    expect(ctx.counts.dependents).toBe(55);
    expect(ctx.rows.dependents).toHaveLength(50);
    expect(ctx.truncated).toBe(true);
    expect(ctx.partialReasons).toEqual(["dependents_truncated"]);
    expect(ctx.rows.instances[0]?.detail).toBe("staging-us-east-1 · eks cluster-1");
  });

  it("falls back to row lengths when result_limits is absent and ignores malformed rows", () => {
    const ctx = normalizeServiceContext(
      "svc",
      { hostnames: [{ hostname: "a.example.test" }, "bad", null], instances: "nope" },
      null,
    );
    expect(ctx.counts.hostnames).toBe(3);
    expect(ctx.rows.hostnames[0]?.title).toBe("a.example.test");
    expect(ctx.rows.instances).toEqual([]);
    expect(ctx.truncated).toBe(false);
    expect(ctx.truth).toBeNull();
  });
});
