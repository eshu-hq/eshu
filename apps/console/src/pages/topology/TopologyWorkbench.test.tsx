import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { TopologyCanvas, TopologyInspector } from "./TopologyCanvasView";
import { TopologyDependenciesTab } from "./TopologyDependenciesTab";
import { TopologyNetworkTab } from "./TopologyNetworkTab";
import { formatTruncationMessages } from "./TopologySharedParts";
import {
  buildTopologyTabSearch,
  pageWindow,
  parseCatalogPageSize,
  parseTopologyTab,
} from "./topologyTabState";
import type { EshuApiClient } from "../../api/client";
import { buildServiceTopology } from "../../api/serviceTopology";

const freshTruth = {
  basis: "authoritative_graph",
  capability: "platform_impact.context_overview",
  freshness: { state: "fresh" },
  level: "exact",
  profile: "local_authoritative",
};

describe("topologyTabState & truncation honesty", () => {
  it("keeps ?service= across tab switches while clearing tab-scoped paging params", () => {
    const start = new URLSearchParams(
      "service=checkout-service&tab=network&section=hostnames&limit=10&offset=20",
    );
    const toDeps = buildTopologyTabSearch(start, "dependencies");
    expect(toDeps.get("service")).toBe("checkout-service");
    expect(toDeps.get("tab")).toBe("dependencies");
    expect(toDeps.get("section")).toBeNull();
    expect(toDeps.get("limit")).toBeNull();
    expect(toDeps.get("offset")).toBeNull();

    const toCanvas = buildTopologyTabSearch(toDeps, "canvas");
    expect(toCanvas.get("service")).toBe("checkout-service");
    expect(toCanvas.get("tab")).toBeNull();
    expect(parseTopologyTab("network")).toBe("network");
    expect(parseTopologyTab("unknown")).toBe("canvas");
    expect(parseCatalogPageSize("25")).toBe(25);
    expect(parseCatalogPageSize("9999")).toBe(50);
    expect(pageWindow(50, 25, 25)).toMatchObject({
      end: 50,
      hasNext: false,
      hasPrevious: true,
      start: 25,
    });
  });

  it("separates exact server list-cap totals from lower-bound upstream read cuts", () => {
    const messages = formatTruncationMessages({
      downstreamReadLimit: 25,
      downstreamRenderLimit: 50,
      listCapSections: ["instances", "dependents"],
      serverRowCap: 50,
      storyDownstreamTruncated: false,
      truncated: true,
      upstreamBoundReasons: ["dependents_truncated"],
      upstreamBoundSections: ["dependents"],
    });
    expect(messages.some((m) => m.includes("exact pre-cut totals"))).toBe(true);
    expect(messages.some((m) => m.includes("counts remain lower bounds"))).toBe(true);
    expect(messages.some((m) => m.includes("downstream_read_limit=25"))).toBe(true);
  });
});

describe("TopologyCanvasView keyboard selection", () => {
  it("selects a node on Enter key and renders inspector edges", () => {
    const graph = buildServiceTopology({
      service: {
        environments: ["prod"],
        freshness: "fresh",
        id: "svc:checkout",
        kind: "service",
        name: "checkout-service",
        repo: "sample/checkout-service",
        truth: "exact",
      },
      trafficPaths: [],
    });
    const onSelect = vi.fn();
    render(<TopologyCanvas graph={graph} onSelect={onSelect} />);

    const workloadNode = screen.getByText("checkout-service").closest('[role="button"]');
    expect(workloadNode).not.toBeNull();
    fireEvent.keyDown(workloadNode!, { key: "Enter" });
    expect(onSelect).toHaveBeenCalledWith(expect.objectContaining({ id: "workload" }));

    const onClose = vi.fn();
    render(
      <TopologyInspector
        graph={graph}
        node={graph.nodes.find((n) => n.id === "workload")!}
        onClose={onClose}
      />,
    );
    expect(screen.getByLabelText("Topology node inspector")).toBeInTheDocument();
    fireEvent.click(screen.getByLabelText("Close topology inspector"));
    expect(onClose).toHaveBeenCalledTimes(1);
  });
});

describe("TopologyNetworkTab & TopologyDependenciesTab controls", () => {
  it("filters network rows and switches sections", async () => {
    const client = {
      get: vi.fn(async () => ({
        data: {
          entrypoints: [
            {
              environment: "prod-us-east-1",
              target: "checkout.example.test",
              type: "hostname",
              visibility: "public",
            },
          ],
          hostnames: [
            {
              environment: "prod-us-east-1",
              hostname: "checkout.example.test",
              relative_path: "values/prod.yaml",
            },
          ],
          instances: [],
          network_paths: [
            {
              environment: "prod-us-east-1",
              from: "checkout.example.test",
              from_type: "hostname",
              path_type: "hostname_to_runtime",
              platform_kind: "eks",
              to: "cluster-1",
              to_type: "runtime_platform",
              visibility: "public",
            },
          ],
          result_limits: {
            entrypoint_count: 1,
            hostname_count: 1,
            instance_count: 0,
            limit: 50,
            network_path_count: 1,
            truncated: false,
          },
        },
        error: null,
        truth: freshTruth,
      })),
    } as unknown as EshuApiClient;

    const setSearchParams = vi.fn();
    render(
      <TopologyNetworkTab
        client={client}
        searchParams={new URLSearchParams()}
        serviceName="checkout-service"
        setSearchParams={setSearchParams}
      />,
    );

    expect(await screen.findByText("checkout.example.test")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Filter network rows"), {
      target: { value: "nonexistent" },
    });
    expect(screen.getByText("No network paths recorded for this service.")).toBeInTheDocument();
  });

  it("updates downstream_read_limit query param when read bound changes", async () => {
    const client = {
      get: vi.fn(async (path: string) => {
        if (path.includes("/context")) {
          return {
            data: {
              consumer_repositories: [],
              dependents: [
                {
                  relationship_types: ["DEPENDS_ON"],
                  repo_id: "repo:storefront",
                  repository: "storefront",
                },
              ],
              result_limits: {
                consumer_count: 0,
                dependent_count: 1,
                downstream_read_limit: 25,
                limit: 50,
                truncated: false,
              },
            },
            error: null,
            truth: freshTruth,
          };
        }
        return {
          data: {
            service_identity: { service_name: "checkout-service" },
            upstream_dependencies: [],
          },
          error: null,
          truth: freshTruth,
        };
      }),
    } as unknown as EshuApiClient;

    const setSearchParams = vi.fn();
    render(
      <TopologyDependenciesTab
        client={client}
        searchParams={new URLSearchParams()}
        serviceName="checkout-service"
        setSearchParams={setSearchParams}
      />,
    );

    expect(await screen.findByText("storefront")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Downstream read limit"), { target: { value: "100" } });
    expect(setSearchParams).toHaveBeenCalledTimes(1);
    const nextParams = setSearchParams.mock.calls[0]?.[0] as URLSearchParams;
    expect(nextParams.get("downstream_read_limit")).toBe("100");
  });
});
