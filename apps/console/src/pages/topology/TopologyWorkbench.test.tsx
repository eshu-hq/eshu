import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { TopologyCanvas, TopologyInspector } from "./TopologyCanvasView";
import { TopologyDependenciesTab } from "./TopologyDependenciesTab";
import { TopologyDerivedTab } from "./TopologyDerivedTab";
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
    expect(parseTopologyTab("derived")).toBe("derived");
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
    expect(screen.getByRole("link", { name: "Repository source for storefront" })).toHaveAttribute(
      "href",
      "/repositories/repo%3Astorefront/source",
    );
    expect(screen.queryByRole("link", { name: "Service story for storefront" })).toBeNull();
    fireEvent.change(screen.getByLabelText("Downstream read limit"), { target: { value: "100" } });
    expect(setSearchParams).toHaveBeenCalledTimes(1);
    const nextParams = setSearchParams.mock.calls[0]?.[0] as URLSearchParams;
    expect(nextParams.get("downstream_read_limit")).toBe("100");
  });

  it("renders plain text when a dependency row has no repoId and marks lower-bound chip counts with +", async () => {
    const client = {
      get: vi.fn(async (path: string) => {
        if (path.includes("/context")) {
          return {
            data: {
              consumer_repositories: [
                {
                  consumer_kinds: ["service_reference_consumer"],
                  evidence_kinds: ["repository_reference", "repository_reference"],
                  repository: "unlinked-consumer",
                },
              ],
              dependents: [
                {
                  relationship_types: ["DEPENDS_ON"],
                  repo_id: "repo:storefront",
                  repository: "storefront",
                },
              ],
              dependents_truncated: true,
              result_limits: {
                consumer_count: 1,
                dependent_count: 25,
                downstream_read_limit: 25,
                limit: 50,
                truncated: true,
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

    render(
      <TopologyDependenciesTab
        client={client}
        searchParams={new URLSearchParams()}
        serviceName="checkout-service"
        setSearchParams={vi.fn()}
      />,
    );

    expect(await screen.findByText("unlinked-consumer")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: /unlinked-consumer/ })).toBeNull();
    expect(screen.getByRole("button", { name: /Dependents\s+25\+/ })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /All edges\s+26\+/ })).toBeInTheDocument();
  });

  it("colors the WAF coverage tile semantically for unprotected vs protected posture", async () => {
    const client = {
      get: vi.fn(async () => ({
        data: {
          entrypoints: [],
          hostnames: [],
          ingress_posture: {
            edge_count: 2,
            reason: "2 unprotected edges",
            tls_terminated: 0,
            tls_termination: "not_terminated",
            waf_coverage: "unprotected",
            waf_protected: 0,
          },
          instances: [],
          network_paths: [],
          result_limits: {
            entrypoint_count: 0,
            hostname_count: 0,
            instance_count: 0,
            limit: 50,
            network_path_count: 0,
            truncated: false,
          },
        },
        error: null,
        truth: freshTruth,
      })),
    } as unknown as EshuApiClient;

    const { container } = render(
      <TopologyNetworkTab
        client={client}
        searchParams={new URLSearchParams()}
        serviceName="checkout-service"
        setSearchParams={vi.fn()}
      />,
    );

    expect(await screen.findByText("unprotected")).toBeInTheDocument();
    const wafTile = container.querySelector(".stat-tile") as HTMLElement | null;
    expect(wafTile?.style.borderTop).toContain("var(--crit)");
  });

  it("renders derived lanes truncation, switches to edges, and recovers on Retry", async () => {
    let failDerive = true;
    const client = {
      get: vi.fn(async () => ({
        data: { service_identity: { service_id: "workload:checkout", service_name: "checkout" } },
        error: null,
        truth: freshTruth,
      })),
      post: vi.fn(async () => {
        if (failDerive) {
          return {
            data: null,
            error: { code: "unavailable", message: "derive worker restarting" },
            truth: null,
          };
        }
        return {
          data: {
            visualization_packet: {
              edges: [
                {
                  id: "e1",
                  relationship: "DEPLOYS_FROM",
                  source: "viznode:repo:gitops",
                  target: "viznode:service:checkout",
                },
              ],
              limitations: ["visualized subgraph is a bounded subset"],
              limits: {
                edge_count: 1,
                max_edges: 120,
                max_nodes: 60,
                node_count: 2,
                ordering: "stable_id",
              },
              nodes: [
                {
                  category: "deployment",
                  id: "viznode:repo:gitops",
                  label: "platform-gitops",
                  role: "deployment_configuration",
                  type: "repository",
                },
                {
                  category: "service",
                  id: "viznode:service:checkout",
                  label: "checkout",
                  role: "workload",
                  type: "service",
                },
              ],
              supported: true,
              title: "checkout",
              truncation: {
                dropped_edge_count: 3,
                dropped_node_count: 2,
                dropped_node_ids: ["n1", "n2"],
                truncated: true,
              },
              view: "service_story",
            },
          },
          error: null,
          truth: { ...freshTruth, capability: "visualization.packet_derivation" },
        };
      }),
    } as unknown as EshuApiClient;

    const setSearchParams = vi.fn();
    render(
      <TopologyDerivedTab
        client={client}
        searchParams={new URLSearchParams()}
        serviceName="checkout"
        setSearchParams={setSearchParams}
      />,
    );

    expect(await screen.findByRole("alert")).toHaveTextContent(/derive worker restarting/);
    expect(screen.queryByTestId("topology-derived-table")).toBeNull();

    failDerive = false;
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));

    expect(await screen.findByTestId("topology-derived-table")).toBeInTheDocument();
    expect(screen.getByTestId("topology-derived-trunc")).toHaveTextContent(/2 dropped nodes/);
    expect(screen.getByText("platform-gitops")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /Edges/ }));
    expect(setSearchParams).toHaveBeenCalledTimes(1);
    expect((setSearchParams.mock.calls[0]?.[0] as URLSearchParams).get("list")).toBe("edges");
  });

  it("forwards canonical serviceId through TopologyNetworkTab /context requests", async () => {
    const get = vi.fn(async () => ({
      data: { name: "runner", entrypoints: [], hostnames: [], instances: [], network_paths: [] },
      error: null,
      truth: freshTruth,
    }));
    const client = { get } as unknown as EshuApiClient;

    render(
      <TopologyNetworkTab
        client={client}
        searchParams={new URLSearchParams()}
        serviceId="workload:repository:r_1:runner"
        serviceName="runner"
        setSearchParams={vi.fn()}
      />,
    );

    await waitFor(() =>
      expect(get).toHaveBeenCalledWith(
        "/api/v0/services/workload%3Arepository%3Ar_1%3Arunner/context",
        expect.anything(),
      ),
    );
  });

  it("wraps derived nodes and edges tables in keyboard-focusable horizontal scroll regions and formats large network stats", async () => {
    const css = readFileSync(resolve(__dirname, "./topologyWorkbench.css"), "utf8");
    const style = document.createElement("style");
    style.textContent = css;
    document.head.appendChild(style);
    try {
      const packetFn = vi.fn(async () => ({
        data: {
          visualization_packet: {
            edges: [
              {
                id: "e1",
                relationship: "CALLS",
                source: "n1",
                target: "n2",
                truth_label: "exact",
              },
            ],
            limitations: [],
            limits: {
              edge_count: 1,
              max_edges: 120,
              max_nodes: 60,
              node_count: 2,
              ordering: "stable_id",
            },
            nodes: [
              {
                category: "service",
                id: "n1",
                label: "checkout-api",
                role: "workload",
                truth_label: "exact",
                type: "service",
              },
              {
                category: "service",
                id: "n2",
                label: "payments-api",
                role: "workload",
                truth_label: "exact",
                type: "service",
              },
            ],
            supported: true,
            title: "checkout-api",
            truncation: { dropped_edge_count: 0, dropped_node_count: 0, truncated: false },
            view: "service_story",
          },
        },
        error: null,
        truth: { ...freshTruth, capability: "visualization.packet_derivation" },
      }));
      const derivedClient = { get: packetFn, post: packetFn } as unknown as EshuApiClient;

      const { rerender, unmount } = render(
        <TopologyDerivedTab
          client={derivedClient}
          searchParams={new URLSearchParams()}
          serviceName="checkout-api"
          setSearchParams={vi.fn()}
        />,
      );

      expect(await screen.findByText("checkout-api")).toBeInTheDocument();
      const nodesRegion = screen.getByRole("region", { name: "Derived nodes table" });
      expect(nodesRegion).toHaveAttribute("tabindex", "0");
      expect(getComputedStyle(nodesRegion).overflowX).toBe("auto");

      rerender(
        <TopologyDerivedTab
          client={derivedClient}
          searchParams={new URLSearchParams("list=edges")}
          serviceName="checkout-api"
          setSearchParams={vi.fn()}
        />,
      );
      const edgesRegion = await screen.findByRole("region", { name: "Derived edges table" });
      expect(edgesRegion).toHaveAttribute("tabindex", "0");
      expect(getComputedStyle(edgesRegion).overflowX).toBe("auto");
      unmount();

      const netClient = {
        get: vi.fn(async () => ({
          data: {
            cloud_resources: [],
            entrypoint_candidates: [],
            ingress_posture: {
              edge_count: 1400,
              reason: "observed",
              tls_terminated: 1400,
              tls_termination: "full",
              waf_coverage: "full",
              waf_protected: 1400,
            },
            instances: [],
            network_paths: [],
            result_limits: { instance_count: 2300, limit: 1500, truncated: false },
            service_identity: { service_name: "checkout-api" },
          },
          error: null,
          truth: freshTruth,
        })),
      } as unknown as EshuApiClient;

      render(
        <TopologyNetworkTab
          client={netClient}
          searchParams={new URLSearchParams()}
          serviceName="checkout-api"
          setSearchParams={vi.fn()}
        />,
      );

      expect(await screen.findByText("1.4k")).toBeInTheDocument();
      expect(screen.getByText("2.3k")).toBeInTheDocument();
      expect(screen.getByText("server cap 1.5k")).toBeInTheDocument();
    } finally {
      style.remove();
    }
  });
});
