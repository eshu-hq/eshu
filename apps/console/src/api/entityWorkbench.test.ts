import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "./client";
import { demoEntityContext, demoEntityResolve } from "./demoEntityWorkbenchFixtures";
import {
  loadEntityContext,
  normalizeEntityContext,
  normalizeEntityMatchPage,
  resolveEntityPage,
} from "./entityWorkbench";

describe("resolveEntityPage", () => {
  it("posts limit and name, adds offset only past the first page, and threads the signal", async () => {
    const postJson = vi.fn(async (_path: string, body: unknown) => {
      const result = demoEntityResolve(body);
      return result.status === 200 ? result.data : {};
    });
    const client = { postJson } as unknown as EshuApiClient;
    const controller = new AbortController();

    const first = await resolveEntityPage(client, {
      limit: 10,
      name: "handleRequest",
      offset: 0,
      signal: controller.signal,
    });
    expect(postJson).toHaveBeenLastCalledWith(
      "/api/v0/entities/resolve",
      { limit: 10, name: "handleRequest" },
      { signal: controller.signal },
    );
    expect(first.rows).toHaveLength(10);
    expect(first.nextOffset).toBe(10);
    expect(first.totalAccuracy).toBe("lower_bound");
    expect(first.windowExhausted).toBe(false);

    const second = await resolveEntityPage(client, {
      limit: 10,
      name: "handleRequest",
      offset: 10,
    });
    expect(postJson).toHaveBeenLastCalledWith(
      "/api/v0/entities/resolve",
      { limit: 10, name: "handleRequest", offset: 10 },
      {},
    );
    expect(second.offset).toBe(10);
    expect(second.rows[0]?.repoName).toBe("demo-svc-11");
  });

  it("flags truncated rows with no continuation as an exhausted resolve window", () => {
    const page = normalizeEntityMatchPage(
      {
        entities: [{ id: "content-entity:x", name: "x", labels: ["Function"] }],
        count: 1,
        limit: 1,
        offset: 199,
        next_offset: null,
        truncated: true,
        pagination: { total_count: 201, total_count_accuracy: "lower_bound" },
      },
      1,
      199,
    );
    expect(page.windowExhausted).toBe(true);
    expect(page.nextOffset).toBeNull();
    expect(page.rows[0]?.kind).toBe("Function");
  });
});

describe("loadEntityContext", () => {
  it("distinguishes Go's server cap from an upstream-bounded read", async () => {
    const get = vi.fn(async (path: string) => {
      const id = decodeURIComponent(path.split("/")[4] ?? "");
      const result = demoEntityContext(id);
      return { data: result.status === 200 ? result.data : null, error: null, truth: null };
    });
    const client = { get } as unknown as EshuApiClient;

    const capped = await loadEntityContext(client, "workload:checkout-service");
    expect(get).toHaveBeenCalledWith("/api/v0/entities/workload%3Acheckout-service/context", {});
    expect(capped.relationships).toHaveLength(50);
    expect(capped.relationshipCount).toBe(64);
    expect(capped.serverCapped).toBe(true);
    expect(capped.upstreamBounded).toBe(false);

    const bounded = await loadEntityContext(client, "content-entity:demo-handle-request-01");
    expect(bounded.serverCapped).toBe(false);
    expect(bounded.upstreamBounded).toBe(true);
    expect(bounded.truncationReason).toBe("k8s_resource_candidate_scan_truncated_at_5000");
    expect(bounded.relationships[0]).toMatchObject({
      direction: "incoming",
      sourceName: "serveHTTP",
      type: "CALLS",
    });
  });

  it("throws the envelope error instead of returning an empty context", async () => {
    const client = {
      get: async () => ({ data: null, error: { code: "not_found", message: "entity not found" } }),
    } as unknown as EshuApiClient;
    await expect(loadEntityContext(client, "content-entity:missing")).rejects.toThrow(
      "entity not found",
    );
  });

  it("treats outgoing graph rows (target only) as outgoing", () => {
    const context = normalizeEntityContext({
      id: "workload:a",
      relationships: [{ type: "USES", target_id: "t", target_name: "T" }],
      result_limits: { limit: 50, relationship_count: 1, truncated: false },
    });
    expect(context.relationships[0]?.direction).toBe("outgoing");
    expect(context.serverCapped).toBe(false);
  });
});
