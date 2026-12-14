import { describe, expect, it } from "vitest";

import {
  normalizeVisualizationPacket,
  serviceStoryVisualizationRequest,
} from "./answerVisualization";
import { demoResponse } from "./demoRouter";
import {
  DEMO_CONTEXT_ROW_CAP,
  DEMO_VIZ_MAX_NODES,
  demoServiceContext,
  demoServiceDerive,
  demoServiceStory,
} from "./demoServiceStoryFixtures";
import { serviceStoryGraph } from "./serviceEvidenceGraph";

describe("demo service-story fixtures", () => {
  it("round-trips the story dossier through derive into a bounded supported packet", () => {
    const story = demoServiceStory("checkout-service");
    const derived = demoServiceDerive(serviceStoryVisualizationRequest(story.data, null));
    const packet = normalizeVisualizationPacket(
      derived.data as Parameters<typeof normalizeVisualizationPacket>[0],
      null,
    );
    expect(packet?.supported).toBe(true);
    // 1 service + 3 upstream + 30 downstream consumers, under the 60-node cap.
    expect(packet?.nodes).toHaveLength(34);
    expect(packet?.limits.maxNodes).toBe(DEMO_VIZ_MAX_NODES);
    expect(packet?.truncation.truncated).toBe(false);
    const graph = serviceStoryGraph(packet);
    expect(graph.nodes.some((node) => node.hero)).toBe(true);
    expect(graph.edges).toHaveLength(33);
  });

  it("serves a small packet for ordinary services and returns an unsupported packet for an empty dossier", () => {
    const small = demoServiceDerive({ source_response: demoServiceStory("ledger-service").data });
    const smallPacket = (small.data.visualization_packet as { nodes: unknown[] }).nodes;
    expect(smallPacket).toHaveLength(14);

    const empty = demoServiceDerive({ source_response: {} });
    expect((empty.data.visualization_packet as { supported: boolean }).supported).toBe(false);
  });

  it("truncates a packet past the node cap with explicit dropped counts", () => {
    const consumers = Array.from({ length: 70 }, (_, i) => ({
      repo_id: `repo:c-${i}`,
      repository: `c-${i}`,
    }));
    const derived = demoServiceDerive({
      source_response: {
        downstream_consumers: { graph_dependents: consumers },
        service_identity: { service_id: "workload:big", service_name: "big" },
      },
    });
    const packet = derived.data.visualization_packet as {
      nodes: unknown[];
      truncation: { dropped_node_count: number; truncated: boolean };
    };
    expect(packet.nodes).toHaveLength(DEMO_VIZ_MAX_NODES);
    expect(packet.truncation.truncated).toBe(true);
    expect(packet.truncation.dropped_node_count).toBe(11);
  });

  it("cuts context lists at the Go row cap and reports pre-cut totals", () => {
    const large = demoServiceContext("payments-api").data;
    expect(large.instances as unknown[]).toHaveLength(DEMO_CONTEXT_ROW_CAP);
    expect(large.result_limits).toMatchObject({ instance_count: 55, limit: 50, truncated: true });

    const small = demoServiceContext("ledger-service").data;
    expect(small.result_limits).toMatchObject({ instance_count: 6, truncated: false });
    expect(small.partial_reasons).toEqual([]);
  });

  it("uses only synthetic identifiers", () => {
    const blob = JSON.stringify([
      demoServiceStory("checkout-service"),
      demoServiceContext("checkout-service"),
    ]);
    expect(blob).not.toMatch(/\b\d{12}\b/);
    expect(blob).toMatch(/example\.test/);
  });
});

describe("demoResponse service-story routes", () => {
  it("dispatches story, context, and derive without hitting the repository story branch", async () => {
    const story = await demoResponse(
      "/api/v0/services/checkout-service/story",
      "GET",
      new URLSearchParams(),
      null,
    );
    expect(story?.capability).toBe("service.story.read");
    const context = await demoResponse(
      "/api/v0/services/team%2Fsvc/context",
      "GET",
      new URLSearchParams(),
      null,
    );
    expect(context?.capability).toBe("service.context.read");
    expect((context?.data as { name: string }).name).toBe("team/svc");
    const derive = await demoResponse(
      "/api/v0/visualizations/derive",
      "POST",
      new URLSearchParams(),
      { source_response: (story?.data ?? {}) as Record<string, unknown>, view: "service_story" },
    );
    expect(derive?.capability).toBe("visualization.derive");
  });
});
