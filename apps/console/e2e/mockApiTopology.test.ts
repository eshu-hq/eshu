// e2e/mockApiTopology.test.ts
// Companion contract test for the /topology workbench (#12819):
// verifies wire parity for GET /api/v0/catalog (bounded paging + 10000 cap),
// GET /api/v0/services/{name}/story, and GET /api/v0/services/{name}/context
// across the Playwright mock handlers and shared demo fixtures.

import type { Route } from "playwright";
import { describe, expect, it } from "vitest";

import { handlePageRoute } from "./mockApiPages.ts";
import { handleServiceStoryRoute } from "./mockApiServiceStory.ts";
import { demoHomeResponse } from "../src/api/demoHomeFixtures.ts";
import { normalizeServiceContext } from "../src/api/serviceContextWorkbench.ts";

function fakeRoute(): {
  fulfilled: { status: number; body: string }[];
  route: Route;
} {
  const fulfilled: { status: number; body: string }[] = [];
  const route = {
    fulfill: async (init: { status: number; body: string }) => {
      fulfilled.push(init);
    },
    request: () => ({
      postDataJSON: () => ({}),
    }),
  } as unknown as Route;
  return { fulfilled, route };
}

describe("mockApi topology workbench contracts", () => {
  it("pages GET /api/v0/catalog with bounded limit/offset and rejects offset > 10000", () => {
    const page1 = demoHomeResponse(
      "GET",
      "/api/v0/catalog",
      new URLSearchParams("limit=2&offset=0"),
    );
    expect(page1?.error).toBeUndefined();
    const d1 = page1?.data as Record<string, unknown>;
    expect(d1.limit).toBe(2);
    expect(d1.offset).toBe(0);
    expect(d1.truncated).toBe(true);
    expect(d1.next_offset).toBe(2);

    const page2 = demoHomeResponse(
      "GET",
      "/api/v0/catalog",
      new URLSearchParams("limit=2&offset=2"),
    );
    const d2 = page2?.data as Record<string, unknown>;
    expect(d2.offset).toBe(2);
    expect(d2.next_offset).toBe(4);

    const overflow = demoHomeResponse(
      "GET",
      "/api/v0/catalog",
      new URLSearchParams("limit=50&offset=10001"),
    );
    expect(overflow?.error?.message).toBe("offset exceeds maximum of 10000");
  });

  it("serves GET /api/v0/services/{name}/story with upstream dependencies and deployment lanes", async () => {
    const { fulfilled, route } = fakeRoute();
    const handled = await handleServiceStoryRoute(
      route,
      "/api/v0/services/checkout-service/story",
      "GET",
    );
    expect(handled).toBe(true);
    const body = JSON.parse(fulfilled[0]?.body ?? "{}") as {
      data: {
        deployment_lanes: unknown[];
        service_identity: { service_name: string };
        upstream_dependencies: unknown[];
      };
      error: unknown;
    };
    expect(body.error).toBeNull();
    expect(body.data.service_identity.service_name).toBe("checkout-service");
    expect(body.data.upstream_dependencies.length).toBeGreaterThan(0);
    expect(body.data.deployment_lanes.length).toBeGreaterThan(0);
  });

  it("serves GET /api/v0/services/{name}/context with network_paths, entrypoints, result_limits, and downstream_read_limit", async () => {
    const { fulfilled, route } = fakeRoute();
    const handled = await handlePageRoute(
      route,
      "/api/v0/services/checkout-service/context",
      "GET",
      new URLSearchParams("downstream_read_limit=25"),
    );
    expect(handled).toBe(true);
    const body = JSON.parse(fulfilled[0]?.body ?? "{}") as {
      data: {
        consumer_repositories: unknown[];
        dependents: unknown[];
        dependents_truncated: boolean;
        entrypoints: unknown[];
        hostnames: unknown[];
        instances: unknown[];
        network_paths: unknown[];
        result_limits: {
          dependent_count: number;
          downstream_read_limit: number;
          instance_count: number;
          limit: number;
          truncated: boolean;
        };
      };
      error: unknown;
    };
    expect(body.error).toBeNull();
    expect(body.data.network_paths.length).toBeGreaterThan(0);
    expect(body.data.entrypoints.length).toBeGreaterThan(0);
    expect(body.data.hostnames.length).toBeGreaterThan(0);
    expect(body.data.instances).toHaveLength(50);
    expect(body.data.dependents).toHaveLength(25);
    expect(body.data.dependents_truncated).toBe(true);
    expect(body.data.consumer_repositories.length).toBeGreaterThan(0);
    expect(body.data.result_limits.limit).toBe(50);
    expect(body.data.result_limits.downstream_read_limit).toBe(25);
    expect(body.data.result_limits.instance_count).toBe(55);
    expect(body.data.result_limits.dependent_count).toBe(25);
    expect(body.data.result_limits.truncated).toBe(true);

    const normalized = normalizeServiceContext(
      "checkout-service",
      body.data as unknown as Record<string, unknown>,
      null,
    );
    expect(normalized.listCapSections).toEqual(["instances"]);
    expect(normalized.upstreamBoundSections).toEqual(["dependents"]);
  });

  it("serves POST /api/v0/visualizations/derive with bounded derived packet from a service story", async () => {
    const storyCall = fakeRoute();
    expect(
      await handleServiceStoryRoute(
        storyCall.route,
        "/api/v0/services/checkout-service/story",
        "GET",
      ),
    ).toBe(true);
    const storyBody = JSON.parse(storyCall.fulfilled[0]?.body ?? "{}") as {
      data: Record<string, unknown>;
    };

    const fulfilled: { status: number; body: string }[] = [];
    const deriveRoute = {
      fulfill: async (init: { status: number; body: string }) => {
        fulfilled.push(init);
      },
      request: () => ({
        postDataJSON: () => ({ source_response: storyBody.data, view: "service_story" }),
      }),
    } as unknown as Route;

    expect(
      await handleServiceStoryRoute(deriveRoute, "/api/v0/visualizations/derive", "POST"),
    ).toBe(true);
    const deriveBody = JSON.parse(fulfilled[0]?.body ?? "{}") as {
      data: {
        visualization_packet: {
          edges: unknown[];
          limits: { max_edges: number; max_nodes: number };
          nodes: unknown[];
          supported: boolean;
          view: string;
        };
      };
      error: unknown;
    };
    expect(deriveBody.error).toBeNull();
    expect(deriveBody.data.visualization_packet.supported).toBe(true);
    expect(deriveBody.data.visualization_packet.view).toBe("service_story");
    expect(deriveBody.data.visualization_packet.nodes.length).toBeGreaterThan(0);
    expect(deriveBody.data.visualization_packet.edges.length).toBeGreaterThan(0);
    expect(deriveBody.data.visualization_packet.limits.max_nodes).toBe(60);
    expect(deriveBody.data.visualization_packet.limits.max_edges).toBe(120);
  });
});
