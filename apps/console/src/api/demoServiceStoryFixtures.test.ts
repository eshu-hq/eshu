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
    // visualization/packet.go UnsupportedVisualizationPacket: view "unsupported",
    // empty node/edge lists, packet caps, and a zero truncation block.
    expect(empty.data.visualization_packet).toMatchObject({
      edges: [],
      limits: { max_edges: 120, max_nodes: 60, ordering: "stable_id" },
      nodes: [],
      supported: false,
      truncation: { dropped_edge_count: 0, dropped_node_count: 0, truncated: false },
      view: "unsupported",
    });
  });

  it("carries the downstream count fields and propagates source truncation into the packet", () => {
    const story = demoServiceStory("checkout-service").data;
    expect(story.downstream_consumers).toMatchObject({
      content_consumer_count: 0,
      graph_dependent_count: 30,
      truncated: false,
    });

    const truncatedDownstream = demoServiceDerive({
      source_response: {
        downstream_consumers: { graph_dependents: [], truncated: true },
        service_identity: { service_id: "workload:s", service_name: "s" },
      },
    });
    const downstreamPacket = truncatedDownstream.data.visualization_packet as {
      limitations: string[];
      truncation: { truncated: boolean };
    };
    expect(downstreamPacket.truncation.truncated).toBe(true);
    expect(downstreamPacket.limitations).toEqual([
      "source story response was already truncated; visualized subgraph is a bounded subset",
    ]);

    const truncatedGraph = demoServiceDerive({
      source_response: {
        evidence_graph: { truncated: true },
        service_identity: { service_id: "workload:s", service_name: "s" },
      },
    });
    expect(
      (truncatedGraph.data.visualization_packet as { truncation: { truncated: boolean } })
        .truncation.truncated,
    ).toBe(true);
  });

  it("emits the Go wire fields on context rows and deployment_overview", () => {
    const data = demoServiceContext("checkout-service").data;
    expect(data).not.toHaveProperty("environments");
    expect(data.deployment_overview).toMatchObject({
      environments: ["prod-us-east-1", "staging-us-east-1"],
    });
    const consumers = data.consumer_repositories as Record<string, unknown>[];
    const kinds = new Set(consumers.flatMap((row) => row.consumer_kinds as string[]));
    expect([...kinds].sort()).toEqual([
      "graph_provisioning_consumer",
      "hostname_reference_consumer",
      "service_reference_consumer",
    ]);
    expect(consumers[0]).toMatchObject({
      graph_relationship_types: ["PROVISIONS_DEPENDENCY_FOR"],
      repo_id: "repo:consumer-config-01",
    });
    expect(consumers.every((row) => !("evidence_count" in row))).toBe(true);
    expect(consumers.flatMap((row) => (row.evidence_kinds as string[] | undefined) ?? [])).toEqual(
      expect.arrayContaining(["repository_reference", "hostname_reference"]),
    );
    const dependents = data.dependents as Record<string, unknown>[];
    expect(dependents[0]).toMatchObject({ repo_id: "repo:consumer-app-01" });
    expect(dependents.every((row) => !("evidence_count" in row))).toBe(true);
    expect(data.result_limits).toMatchObject({ downstream_read_limit: 25 });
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
    expect(story?.capability).toBe("platform_impact.context_overview");
    const context = await demoResponse(
      "/api/v0/services/team%2Fsvc/context",
      "GET",
      new URLSearchParams(),
      null,
    );
    expect(context?.capability).toBe("platform_impact.context_overview");
    expect((context?.data as { name: string }).name).toBe("team/svc");
    const derive = await demoResponse(
      "/api/v0/visualizations/derive",
      "POST",
      new URLSearchParams(),
      { source_response: (story?.data ?? {}) as Record<string, unknown>, view: "service_story" },
    );
    expect(derive?.capability).toBe("visualization.packet_derivation");
  });
});
