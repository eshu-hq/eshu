// e2e/mockApiServiceStory.test.ts
import type { Route } from "playwright";
import { describe, expect, it } from "vitest";

import { handleServiceStoryRoute } from "./mockApiServiceStory.ts";

function fakeRoute(body?: unknown): {
  route: Route;
  fulfilled: { status: number; body: string }[];
} {
  const fulfilled: { status: number; body: string }[] = [];
  const route = {
    fulfill: async (init: { status: number; body: string }) => {
      fulfilled.push(init);
    },
    request: () => ({
      postDataJSON: () => {
        if (body === undefined) throw new Error("no body");
        return body;
      },
    }),
  } as unknown as Route;
  return { fulfilled, route };
}

describe("mockApiServiceStory", () => {
  it("serves the service story dossier in an envelope", async () => {
    const { fulfilled, route } = fakeRoute();
    const handled = await handleServiceStoryRoute(
      route,
      "/api/v0/services/ledger-service/story",
      "GET",
    );
    expect(handled).toBe(true);
    const body = JSON.parse(fulfilled[0]?.body ?? "{}");
    expect(body.error).toBeNull();
    expect(body.truth.capability).toBe("platform_impact.context_overview");
    expect(body.data.service_identity.service_name).toBe("ledger-service");
  });

  it("derives a packet from the posted dossier and tolerates a missing body", async () => {
    const dossier = (await (async () => {
      const { fulfilled, route } = fakeRoute();
      await handleServiceStoryRoute(route, "/api/v0/services/checkout-service/story", "GET");
      return JSON.parse(fulfilled[0]?.body ?? "{}").data;
    })()) as Record<string, unknown>;

    const derived = fakeRoute({ source_response: dossier, view: "service_story" });
    expect(
      await handleServiceStoryRoute(derived.route, "/api/v0/visualizations/derive", "POST"),
    ).toBe(true);
    const packet = JSON.parse(derived.fulfilled[0]?.body ?? "{}").data.visualization_packet;
    expect(packet.supported).toBe(true);
    expect(packet.nodes).toHaveLength(34);

    const empty = fakeRoute();
    await handleServiceStoryRoute(empty.route, "/api/v0/visualizations/derive", "POST");
    expect(JSON.parse(empty.fulfilled[0]?.body ?? "{}").data.visualization_packet.supported).toBe(
      false,
    );
  });

  it("falls through for unrelated routes and methods", async () => {
    const { fulfilled, route } = fakeRoute();
    expect(await handleServiceStoryRoute(route, "/api/v0/services/x/context", "GET")).toBe(false);
    expect(await handleServiceStoryRoute(route, "/api/v0/services/x/story", "POST")).toBe(false);
    expect(fulfilled).toEqual([]);
  });
});
