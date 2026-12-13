import { describe, expect, it } from "vitest";

import { EshuApiClient } from "../src/api/client";
import { availableImpactGraphs } from "../src/api/impactGraph";
import { loadImpactReview } from "../src/api/impactReview";
import type { ImpactReview } from "../src/api/impactReviewTypes";
import { loadDeployableUnitPacket } from "../src/api/investigationPacket";
import {
  IMPACT_MOCK_DISAGREEING_SERVICE,
  IMPACT_MOCK_PACKET,
  IMPACT_MOCK_SERVICE,
  impactMockResponse,
} from "./mockApiImpact.ts";

// mockClient is a real EshuApiClient whose fetcher answers from the e2e mock
// bodies, so status codes, error bodies, and envelopes take the same parse
// path a live server response does.
function mockClient(): { readonly client: EshuApiClient; readonly bodies: unknown[] } {
  const bodies: unknown[] = [];
  const client = new EshuApiClient({
    baseUrl: "http://mock.test",
    fetcher: async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const url = new URL(new Request(input).url);
      const method = init?.method ?? "GET";
      const body = typeof init?.body === "string" ? (JSON.parse(init.body) as unknown) : null;
      bodies.push(body);
      const response = impactMockResponse(url.pathname, method, url.searchParams, body);
      if (response === null) throw new Error(`unmocked ${method} ${url.pathname}`);
      return Response.json(response.body, { status: response.status });
    },
  });
  return { bodies, client };
}

function optionsFor(review: ImpactReview) {
  return availableImpactGraphs(
    review.input.target,
    review.input.targetKind,
    review.blast,
    review.changeSurface,
    review.deploymentTrace,
    { graph: review.graph, presentation: review.graphPresentation },
  );
}

describe("impactMockResponse", () => {
  it("ignores other paths and methods", () => {
    const params = new URLSearchParams();
    expect(impactMockResponse("/api/v0/repositories", "GET", params, null)).toBeNull();
    expect(impactMockResponse("/api/v0/impact/blast-radius", "GET", params, null)).toBeNull();
    expect(
      impactMockResponse("/api/v0/investigations/deployable-unit/packet", "POST", params, {}),
    ).toBeNull();
  });

  it("serves a service review whose change surface and deployment graphs both verify", async () => {
    const { client } = mockClient();
    const review = await loadImpactReview(client, {
      target: IMPACT_MOCK_SERVICE,
      targetKind: "service",
    });

    expect(review.blast.status).toBe("skipped");
    expect(review.changeSurface.status).toBe("ready");
    expect(review.deploymentTrace.status).toBe("ready");
    if (review.changeSurface.status !== "ready" || review.deploymentTrace.status !== "ready")
      return;
    const change = review.changeSurface.data;
    expect(change.resolution.status).toBe("resolved");
    expect(change.impact.totalCount).toBe(3);
    expect(change.directImpact.map((node) => node.name)).toEqual([
      "payments-api",
      "checkout-assets",
    ]);
    expect(change.codeSurface.symbols).toHaveLength(7);
    expect(change.codeSurface.symbols.every((symbol) => symbol.repoId.length > 0)).toBe(true);
    expect(review.deploymentTrace.truth?.capability).toBe("platform_impact.deployment_chain");
    expect(review.deploymentTrace.data.workloadId).toBe(change.resolution.selected?.id);

    expect(review.graphPresentation.mode).toBe("change_surface");
    expect(review.graphPresentation.limitations).toEqual([]);
    const modes = optionsFor(review).map((option) => option.mode);
    expect(modes).toEqual(["change_surface", "deployment_trace"]);
  });

  it("serves a repository review with blast radius and change surface graphs", async () => {
    const { bodies, client } = mockClient();
    const review = await loadImpactReview(client, {
      limit: 10,
      target: IMPACT_MOCK_SERVICE,
      targetKind: "repository",
    });

    expect(bodies).toContainEqual({
      limit: 10,
      target: IMPACT_MOCK_SERVICE,
      target_type: "repository",
    });
    expect(review.blast.status).toBe("ready");
    if (review.blast.status !== "ready") return;
    expect(review.blast.data.affected.map((entity) => entity.repoId)).toEqual([
      "repository:payments-api",
      "repository:ledger-service",
    ]);
    expect(review.blast.data.limit).toBe(10);
    expect(review.graphPresentation.mode).toBe("blast_radius");
    expect(optionsFor(review).map((option) => option.mode)).toEqual([
      "change_surface",
      "blast_radius",
    ]);
  });

  it("keeps the identity-disagreement limitation for a mismatched trace", async () => {
    const { client } = mockClient();
    const review = await loadImpactReview(client, {
      target: IMPACT_MOCK_DISAGREEING_SERVICE,
      targetKind: "service",
    });

    expect(review.deploymentTrace.status).toBe("ready");
    expect(review.graphPresentation.limitations).toContain(
      "deployment topology not selected because trace and change-surface workload identities disagree",
    );
    expect(optionsFor(review).some((option) => option.mode === "deployment_trace")).toBe(false);
  });

  it("answers an unknown service with no match and the typed trace 404", async () => {
    const { client } = mockClient();
    const review = await loadImpactReview(client, { target: "unknown-api", targetKind: "service" });

    expect(review.changeSurface.status).toBe("ready");
    if (review.changeSurface.status === "ready") {
      expect(review.changeSurface.data.impact.totalCount).toBe(0);
      expect(review.changeSurface.data.resolution.status).toBe("no_match");
    }
    expect(review.deploymentTrace.status).toBe("unavailable");
    if (review.deploymentTrace.status === "unavailable") {
      expect(review.deploymentTrace.error).toBe("service_not_found: service not found");
    }
  });

  it("rejects missing required fields the way the Go handlers do", () => {
    const params = new URLSearchParams();
    expect(impactMockResponse("/api/v0/impact/blast-radius", "POST", params, {})).toEqual({
      body: { detail: "target is required", error: "Bad Request" },
      status: 400,
    });
    expect(
      impactMockResponse("/api/v0/impact/blast-radius", "POST", params, { target: "x" })?.body,
    ).toEqual({ detail: "target_type is required", error: "Bad Request" });
    expect(
      impactMockResponse("/api/v0/impact/blast-radius", "POST", params, {
        target: "x",
        target_type: "service",
      })?.status,
    ).toBe(400);
    expect(
      impactMockResponse("/api/v0/impact/change-surface/investigate", "POST", params, { limit: 5 })
        ?.status,
    ).toBe(400);
    expect(
      impactMockResponse("/api/v0/impact/change-surface/investigate", "POST", params, {
        changed_paths: ["src/a.ts"],
      })?.body,
    ).toEqual({
      detail: "repo_id is required when changed_paths are provided",
      error: "Bad Request",
    });
    expect(
      impactMockResponse("/api/v0/impact/trace-deployment-chain", "POST", params, {})?.body,
    ).toEqual({ detail: "service_name is required", error: "Bad Request" });
    expect(
      impactMockResponse("/api/v0/impact/blast-radius", "POST", params, {
        target: "x",
        target_type: "repository",
        depth: 2,
      })?.body,
    ).toEqual({ detail: 'invalid JSON: json: unknown field "depth"', error: "Bad Request" });
  });

  it("normalizes default and over-max limits and depths like the Go handlers", () => {
    const params = new URLSearchParams();
    const blastDefault = impactMockResponse("/api/v0/impact/blast-radius", "POST", params, {
      target: IMPACT_MOCK_SERVICE,
      target_type: "repository",
    });
    expect((blastDefault?.body as { data: { limit: number } }).data.limit).toBe(50);

    const blastOverMax = impactMockResponse("/api/v0/impact/blast-radius", "POST", params, {
      limit: 500,
      target: IMPACT_MOCK_SERVICE,
      target_type: "repository",
    });
    expect((blastOverMax?.body as { data: { limit: number } }).data.limit).toBe(200);

    const surfaceDefault = impactMockResponse(
      "/api/v0/impact/change-surface/investigate",
      "POST",
      params,
      { service_name: IMPACT_MOCK_SERVICE },
    );
    expect(
      (surfaceDefault?.body as { data: { scope: { limit: number; max_depth: number } } }).data
        .scope,
    ).toMatchObject({ limit: 25, max_depth: 4 });

    const surfaceOverMax = impactMockResponse(
      "/api/v0/impact/change-surface/investigate",
      "POST",
      params,
      { limit: 250, max_depth: 20, service_name: IMPACT_MOCK_SERVICE },
    );
    expect(
      (surfaceOverMax?.body as { data: { scope: { limit: number; max_depth: number } } }).data
        .scope,
    ).toMatchObject({ limit: 100, max_depth: 8 });

    const surfaceNonPositive = impactMockResponse(
      "/api/v0/impact/change-surface/investigate",
      "POST",
      params,
      { limit: 0, max_depth: -2, service_name: IMPACT_MOCK_SERVICE },
    );
    expect(
      (surfaceNonPositive?.body as { data: { scope: { limit: number; max_depth: number } } }).data
        .scope,
    ).toMatchObject({ limit: 25, max_depth: 4 });
  });

  it("serves the deployable-unit packet through the real packet loader", async () => {
    const { client } = mockClient();
    const result = await loadDeployableUnitPacket(client, {
      generationId: IMPACT_MOCK_PACKET.generationId,
      maxSourceFacts: 50,
      repositoryId: "repository:checkout-service",
      scopeId: IMPACT_MOCK_PACKET.scopeId,
    });

    expect(result.packet.packetId).toBe("investigation-evidence-packet:scope-demo:gen-demo-1");
    expect(result.packet.schema).toBe("investigation_evidence_packet.v2");
    expect(result.packet.bounds).toEqual({ max_source_facts: 50, truncated: false });
    expect(result.packet.identity).toMatchObject({
      scope: { repository_id: "repository:checkout-service", scope_id: "scope-demo" },
    });
    expect(result.packet.missingEvidence).toHaveLength(1);
    expect(result.truth.capability).toBe("admission_decisions.list");
  });

  it("rejects a packet request without scope_id or generation_id with HTTP 400", async () => {
    const { client } = mockClient();
    await expect(
      loadDeployableUnitPacket(client, { generationId: "", scopeId: "scope-demo" }),
    ).rejects.toMatchObject({
      status: 400,
      message: "invalid_argument: scope_id and generation_id are required",
    });
  });
});
