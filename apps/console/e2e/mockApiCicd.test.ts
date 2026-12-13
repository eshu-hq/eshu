import { describe, expect, it } from "vitest";

import { loadCICDDeployments, loadCICDRuns } from "../src/api/cicdReadModels";
import {
  loadCICDRunCorrelationInventory,
  loadCICDRunCorrelationReview,
  loadCICDRunCorrelationsList,
} from "../src/api/cicdRunCorrelations";
import { EshuApiClient } from "../src/api/client";
import { inspectionRequest } from "../src/test/inspectionRequest";
import {
  cicdMockResponse,
  MOCK_CICD_CORRELATIONS,
  MOCK_CICD_DEPLOYMENTS,
  MOCK_CICD_RUNS,
} from "./mockApiCicd.ts";

function mockClient(): EshuApiClient {
  return new EshuApiClient({
    baseUrl: "http://mock.test",
    fetcher: async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const req = inspectionRequest(input, init);
      const url = new URL(req.url);
      const result = cicdMockResponse(url.pathname, req.method, url.searchParams);
      if (result === null) {
        return Response.json(
          { detail: `unmocked ${url.pathname}`, error: "Not Found" },
          { status: 404 },
        );
      }
      return Response.json(result.body, { status: result.status });
    },
  });
}

describe("cicdMockResponse", () => {
  it("ignores unrelated paths and non-GET methods", () => {
    expect(cicdMockResponse("/api/v0/repositories", "GET", new URLSearchParams())).toBeNull();
    expect(cicdMockResponse("/api/v0/ci-cd/runs", "POST", new URLSearchParams())).toBeNull();
  });

  it("serves count, grouped inventory with offset paging, and anchored correlation list", async () => {
    const client = mockClient();
    const review = await loadCICDRunCorrelationReview(client, {
      limit: 1,
      repositoryId: "repository:checkout-service",
    });

    expect(review.count.status).toBe("ready");
    expect(review.inventory.status).toBe("ready");
    expect(review.list.status).toBe("ready");
    if (review.count.status === "ready") {
      expect(review.count.data.totalCorrelations).toBe(2);
      expect(review.count.data.byOutcome).toEqual({ ambiguous: 1, exact: 1 });
    }
    if (review.list.status === "ready") {
      expect(review.list.data.correlations).toHaveLength(1);
      expect(review.list.data.correlations[0]?.environmentEvidence).toBe("deploy_event");
      expect(review.list.data.collectorReadiness?.readinessState).toBe("ready_with_results");
      expect(review.list.data.evidenceSummary.staticWorkflowArtifacts.paths).toContain(
        ".github/workflows/deploy.yml",
      );
      expect(review.list.data.nextCursor?.afterCorrelationId).toBe("corr:001");

      const page2 = await loadCICDRunCorrelationsList(client, {
        afterCorrelationId: review.list.data.nextCursor?.afterCorrelationId,
        limit: 1,
        repositoryId: "repository:checkout-service",
      });
      expect(page2.status).toBe("ready");
      if (page2.status === "ready") {
        expect(page2.data.correlations[0]?.correlationId).toBe("corr:003");
        expect(page2.data.correlations[0]?.environmentEvidence).toBe("declared");
        expect(page2.data.truncated).toBe(false);
      }
    }

    const invPage1 = await loadCICDRunCorrelationInventory(client, {
      inventoryGroup: "environment",
      inventoryLimit: 1,
      inventoryOffset: 0,
    });
    expect(invPage1.status).toBe("ready");
    if (invPage1.status === "ready") {
      expect(invPage1.data.buckets).toHaveLength(1);
      expect(invPage1.data.truncated).toBe(true);
      expect(invPage1.data.nextOffset).toBe(1);
    }
  });

  it("pages runs and deployments via opaque cursors and applies filters", async () => {
    const client = mockClient();
    const runs1 = await loadCICDRuns(client, { limit: 2 });
    expect(runs1.runs).toHaveLength(2);
    expect(runs1.truncated).toBe(true);
    expect(runs1.nextCursor).not.toBeNull();
    const runs2 = await loadCICDRuns(client, { cursor: runs1.nextCursor ?? undefined, limit: 2 });
    expect(runs1.runs.length + runs2.runs.length).toBe(MOCK_CICD_RUNS.length);
    expect(runs2.truncated).toBe(false);

    const deps1 = await loadCICDDeployments(client, { limit: 2 });
    expect(deps1.deployments).toHaveLength(2);
    expect(deps1.truncated).toBe(true);
    const deps2 = await loadCICDDeployments(client, {
      cursor: deps1.nextCursor ?? undefined,
      limit: 2,
    });
    expect(deps1.deployments.length + deps2.deployments.length).toBe(MOCK_CICD_DEPLOYMENTS.length);
    expect(deps2.truncated).toBe(false);
  });

  it("returns Go plain WriteError 400 shapes and matches list vs aggregate outcome behavior", () => {
    const countBadOutcome = cicdMockResponse(
      "/api/v0/ci-cd/run-correlations/count",
      "GET",
      new URLSearchParams("outcome=bad"),
    );
    expect(countBadOutcome).toEqual({
      body: {
        detail: "outcome must be one of exact, derived, ambiguous, unresolved, rejected",
        error: "Bad Request",
      },
      status: 400,
    });

    // Inventory checks limit/offset before outcome, matching Go handler order.
    expect(
      cicdMockResponse(
        "/api/v0/ci-cd/run-correlations/inventory",
        "GET",
        new URLSearchParams("limit=abc&outcome=bad"),
      ),
    ).toEqual({
      body: { detail: "limit must be a positive integer", error: "Bad Request" },
      status: 400,
    });
    expect(
      cicdMockResponse(
        "/api/v0/ci-cd/run-correlations/inventory",
        "GET",
        new URLSearchParams("limit=501"),
      ),
    ).toEqual({
      body: { detail: "limit exceeds maximum", error: "Bad Request" },
      status: 400,
    });
    expect(
      cicdMockResponse(
        "/api/v0/ci-cd/run-correlations/inventory",
        "GET",
        new URLSearchParams("group_by=bad"),
      ),
    ).toEqual({
      body: {
        detail: "group_by must be one of outcome, environment, repository_id, provider",
        error: "Bad Request",
      },
      status: 400,
    });

    // List does NOT reject unknown outcome values; Go returns 200 with 0 rows.
    const listUnknownOutcome = cicdMockResponse(
      "/api/v0/ci-cd/run-correlations",
      "GET",
      new URLSearchParams("repository_id=repository:checkout-service&outcome=bad&limit=25"),
    );
    expect(listUnknownOutcome?.status).toBe(200);
    expect((listUnknownOutcome?.body.data as { readonly count: number }).count).toBe(0);

    expect(
      cicdMockResponse("/api/v0/ci-cd/run-correlations", "GET", new URLSearchParams("limit=25")),
    ).toMatchObject({
      body: { detail: expect.stringContaining("is required"), error: "Bad Request" },
      status: 400,
    });
    expect(
      cicdMockResponse(
        "/api/v0/ci-cd/run-correlations",
        "GET",
        new URLSearchParams("provider_run_id=1234&limit=25"),
      ),
    ).toEqual({
      body: {
        detail: "provider is required when provider_run_id is the only anchor",
        error: "Bad Request",
      },
      status: 400,
    });
    expect(
      cicdMockResponse(
        "/api/v0/ci-cd/run-correlations",
        "GET",
        new URLSearchParams("repository_id=repository:checkout-service&limit=abc"),
      ),
    ).toEqual({
      body: { detail: "limit must be between 1 and 200", error: "Bad Request" },
      status: 400,
    });
    expect(
      cicdMockResponse("/api/v0/ci-cd/runs", "GET", new URLSearchParams("cursor=not-valid-base64")),
    ).toMatchObject({
      body: { detail: expect.stringContaining("cursor is invalid"), error: "Bad Request" },
      status: 400,
    });
    expect(MOCK_CICD_CORRELATIONS.length).toBeGreaterThanOrEqual(3);
  });
});
