import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { TopologyPage } from "./TopologyPage";
import type { EshuApiClient } from "../api/client";
import { demoServiceDerive } from "../api/demoServiceStoryFixtures";
import { emptyConsoleModel } from "../console/liveModel";
import type { ConsoleModel } from "../console/types";

const freshTruth = {
  basis: "authoritative_graph",
  capability: "platform_impact.context_overview",
  freshness: { state: "fresh" },
  level: "exact",
  profile: "local_authoritative",
};

function modelWithServices(): ConsoleModel {
  return {
    ...emptyConsoleModel(),
    services: [
      {
        freshness: "fresh",
        id: "svc-alpha",
        kind: "service",
        name: "alpha-service",
        repo: "sample/alpha-service",
        environments: ["prod"],
        truth: "exact",
      },
      {
        freshness: "fresh",
        id: "svc-beta",
        kind: "service",
        name: "beta-service",
        repo: "sample/beta-service",
        environments: ["prod"],
        truth: "exact",
      },
    ],
  };
}

function emptyModel(): ConsoleModel {
  return emptyConsoleModel();
}

function storyEnvelope(serviceName = "alpha-service") {
  return {
    data: {
      edge_runtime_evidence: {
        cloudfront_distributions: [
          {
            aliases: [`${serviceName}.example.test`],
            domain_name: "d123.cloudfront.example.test",
            id: "EDIST-ALPHA",
            origins: [{ id: "origin-alb-alpha" }],
          },
        ],
      },
      service_identity: {
        repo_name: `sample/${serviceName}`,
        service_name: serviceName,
      },
      upstream_dependencies: [
        {
          confidence: 0.92,
          relationship_type: "DEPLOYS_FROM",
          source: "platform-gitops",
          source_repo_id: "repo:platform-gitops",
        },
      ],
    },
    error: null,
    truth: freshTruth,
  };
}

function contextEnvelope(serviceName = "alpha-service", totalRows = 55) {
  const instances = Array.from({ length: Math.min(50, totalRows) }, (_, i) => ({
    environment: "prod-us-east-1",
    instance_id: `instance:${serviceName}:${String(i + 1).padStart(2, "0")}`,
    materialization_provenance: ["argocd_application_set"],
    platforms: [{ platform_kind: "eks", platform_name: "cluster-1" }],
  }));
  const dependents = Array.from({ length: Math.min(50, totalRows) }, (_, i) => ({
    relationship_types: ["DEPENDS_ON"],
    repo_id: `repo:dependent-${String(i + 1).padStart(2, "0")}`,
    repository: `dependent-${String(i + 1).padStart(2, "0")}`,
  }));
  return {
    data: {
      consumer_repositories: [
        {
          consumer_kinds: ["service_reference_consumer"],
          evidence_kinds: ["repository_reference"],
          repo_id: "repo:consumer-config-01",
          repository: "consumer-config-01",
        },
      ],
      dependents,
      dependents_truncated: false,
      entrypoints: [
        {
          environment: "prod-us-east-1",
          target: `${serviceName}.example.test`,
          type: "hostname",
          visibility: "public",
        },
      ],
      hostnames: [
        {
          environment: "prod-us-east-1",
          hostname: `${serviceName}.example.test`,
          relative_path: "values/prod.yaml",
        },
      ],
      instances,
      limitations: totalRows > 50 ? ["dependents_truncated"] : [],
      name: serviceName,
      network_paths: [
        {
          environment: "prod-us-east-1",
          from: `${serviceName}.example.test`,
          from_type: "hostname",
          path_type: "hostname_to_runtime",
          platform_kind: "eks",
          to: "cluster-1",
          to_type: "runtime_platform",
          visibility: "public",
        },
      ],
      partial_reasons: totalRows > 50 ? ["dependents_truncated"] : [],
      result_limits: {
        consumer_count: 1,
        dependent_count: totalRows,
        downstream_read_limit: 25,
        entrypoint_count: 1,
        hostname_count: 1,
        instance_count: totalRows,
        limit: 50,
        network_path_count: 1,
        truncated: totalRows > 50,
      },
    },
    error: null,
    truth: freshTruth,
  };
}

function catalogEnvelope(
  workloads: readonly { readonly id: string; readonly name: string }[],
  opts: {
    readonly limit?: number;
    readonly nextOffset?: number;
    readonly offset?: number;
    readonly repositories?: readonly { readonly id: string; readonly name: string }[];
    readonly truncated?: boolean;
    readonly workloadsTruncated?: boolean;
  } = {},
) {
  const repos = opts.repositories ?? [];
  const workloadsTruncated = opts.workloadsTruncated ?? opts.truncated ?? false;
  return {
    data: {
      count: workloads.length + repos.length,
      limit: opts.limit ?? 50,
      ...(opts.nextOffset !== undefined ? { next_offset: opts.nextOffset } : {}),
      offset: opts.offset ?? 0,
      repositories: repos,
      services: workloads,
      truncated: opts.truncated ?? workloadsTruncated,
      workloads,
      workloads_truncated: workloadsTruncated,
    },
    error: null,
    truth: freshTruth,
  };
}

describe("TopologyPage", () => {
  it("loads the selected service topology from live story evidence and renders standalone without Router", async () => {
    const client = {
      get: vi.fn(async (path: string) => {
        if (path.includes("/story")) return storyEnvelope("alpha-service");
        return { data: {}, error: null, truth: freshTruth };
      }),
    } as unknown as EshuApiClient;

    render(<TopologyPage client={client} model={modelWithServices()} onOpenService={vi.fn()} />);

    expect(screen.getByRole("heading", { name: "Topology" })).toBeInTheDocument();
    expect(screen.getByText("GET /api/v0/services/{name}/story")).toBeInTheDocument();
    expect(screen.getByText("GET /api/v0/services/{name}/context")).toBeInTheDocument();
    expect(screen.getByText("POST /api/v0/visualizations/derive")).toBeInTheDocument();
    await waitFor(() => expect(screen.getByText("alpha-service.example.test")).toBeInTheDocument());
    expect(screen.getByText("EDIST-ALPHA")).toBeInTheDocument();
    expect(screen.getByText("sample/alpha-service")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Service story" })).toHaveAttribute(
      "href",
      "/service-story/alpha-service",
    );
    expect(screen.getByRole("link", { name: "Service report" })).toHaveAttribute(
      "href",
      "/service-report/alpha-service",
    );
  });

  it("switches services through the picker without mutating when no live client exists", () => {
    render(<TopologyPage client={undefined} model={modelWithServices()} onOpenService={vi.fn()} />);

    expect(screen.getByText("Entry evidence pending")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Service"), { target: { value: "beta-service" } });
    expect((screen.getByLabelText("Service") as HTMLSelectElement).value).toBe("beta-service");
    expect(screen.getByText("Entry evidence pending")).toBeInTheDocument();
  });

  it("fetches bounded catalog pages when model.services is empty and supports 2-hop pagination", async () => {
    const get = vi.fn(async (path: string, _options?: { readonly signal?: AbortSignal }) => {
      if (path.includes("/catalog?limit=50&offset=0")) {
        return catalogEnvelope(
          [
            { id: "repo-gamma", name: "gamma-service" },
            { id: "repo-delta", name: "delta-service" },
          ],
          { limit: 50, nextOffset: 50, offset: 0, truncated: true },
        );
      }
      if (path.includes("/catalog?limit=50&offset=50")) {
        return catalogEnvelope([{ id: "repo-epsilon", name: "epsilon-service" }], {
          limit: 50,
          nextOffset: 100,
          offset: 50,
          truncated: true,
        });
      }
      if (path.includes("/catalog?limit=50&offset=100")) {
        return catalogEnvelope([{ id: "repo-zeta", name: "zeta-service" }], {
          limit: 50,
          offset: 100,
          truncated: false,
        });
      }
      return { data: {}, error: null, truth: freshTruth };
    });
    const client = { get } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/topology"]}>
        <TopologyPage client={client} model={emptyModel()} onOpenService={vi.fn()} />
      </MemoryRouter>,
    );

    await waitFor(() =>
      expect(screen.getByRole("option", { name: "gamma-service" })).toBeInTheDocument(),
    );
    expect(screen.getByRole("option", { name: "delta-service" })).toBeInTheDocument();
    expect((screen.getByLabelText("Service") as HTMLSelectElement).value).toBe("delta-service");
    expect(screen.getByText("catalog truncated")).toBeInTheDocument();

    // Hop 1: offset 0 -> offset 50
    fireEvent.click(screen.getByRole("button", { name: "Next catalog page" }));
    await waitFor(() =>
      expect(screen.getByRole("option", { name: "epsilon-service" })).toBeInTheDocument(),
    );
    const hop1Call = get.mock.calls.find(([p]) => p === "/api/v0/catalog?limit=50&offset=50");
    expect(hop1Call).toBeDefined();
    expect((hop1Call?.[1] as { signal?: AbortSignal } | undefined)?.signal).toBeInstanceOf(
      AbortSignal,
    );

    // Hop 2: offset 50 -> offset 100
    fireEvent.click(screen.getByRole("button", { name: "Next catalog page" }));
    await waitFor(() =>
      expect(screen.getByRole("option", { name: "zeta-service" })).toBeInTheDocument(),
    );
    const hop2Call = get.mock.calls.find(([p]) => p === "/api/v0/catalog?limit=50&offset=100");
    expect(hop2Call).toBeDefined();
    expect((hop2Call?.[1] as { signal?: AbortSignal } | undefined)?.signal).toBeInstanceOf(
      AbortSignal,
    );
  });

  it("disables Next catalog page when workloads are exhausted and never mixes repositories into page 2", async () => {
    const get = vi.fn(async (path: string) => {
      if (path.includes("/catalog?limit=50&offset=0")) {
        return catalogEnvelope([{ id: "wl-1", name: "billing-service" }], {
          limit: 50,
          nextOffset: 50,
          offset: 0,
          repositories: [
            { id: "repo-1", name: "gitops-infra" },
            { id: "repo-2", name: "terraform-live" },
          ],
          truncated: true,
          workloadsTruncated: true,
        });
      }
      if (path.includes("/catalog?limit=50&offset=50")) {
        return catalogEnvelope([], {
          limit: 50,
          nextOffset: 100,
          offset: 50,
          repositories: [
            { id: "repo-3", name: "shared-helm-charts" },
            { id: "repo-4", name: "iac-network" },
          ],
          truncated: true,
          workloadsTruncated: false,
        });
      }
      return { data: {}, error: null, truth: freshTruth };
    });
    const client = { get } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/topology"]}>
        <TopologyPage client={client} model={emptyModel()} onOpenService={vi.fn()} />
      </MemoryRouter>,
    );

    await waitFor(() =>
      expect(screen.getByRole("option", { name: "billing-service" })).toBeInTheDocument(),
    );
    expect(screen.queryByRole("option", { name: "gitops-infra" })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Next catalog page" }));
    await waitFor(() =>
      expect(get.mock.calls.some(([p]) => p === "/api/v0/catalog?limit=50&offset=50")).toBe(true),
    );
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Next catalog page" })).toBeDisabled(),
    );
    expect(screen.queryByRole("option", { name: "shared-helm-charts" })).not.toBeInTheDocument();
    expect(screen.queryByRole("option", { name: "iac-network" })).not.toBeInTheDocument();
  });

  it("advances Next catalog page on repositories-only catalogs when truncated", async () => {
    const get = vi.fn(async (path: string) => {
      if (path.includes("/catalog?limit=50&offset=0")) {
        return catalogEnvelope([], {
          limit: 50,
          nextOffset: 50,
          offset: 0,
          repositories: [{ id: "repo-1", name: "alpha-repo" }],
          truncated: true,
          workloadsTruncated: false,
        });
      }
      if (path.includes("/catalog?limit=50&offset=50")) {
        return catalogEnvelope([], {
          limit: 50,
          offset: 50,
          repositories: [{ id: "repo-2", name: "beta-repo" }],
          truncated: false,
          workloadsTruncated: false,
        });
      }
      return { data: {}, error: null, truth: freshTruth };
    });
    const client = { get } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/topology"]}>
        <TopologyPage client={client} model={emptyModel()} onOpenService={vi.fn()} />
      </MemoryRouter>,
    );

    await waitFor(() =>
      expect(screen.getByRole("option", { name: "alpha-repo" })).toBeInTheDocument(),
    );
    expect(screen.getByText("catalog truncated")).toBeInTheDocument();
    const nextBtn = screen.getByRole("button", { name: "Next catalog page" });
    expect(nextBtn).toBeEnabled();

    fireEvent.click(nextBtn);
    await waitFor(() =>
      expect(screen.getByRole("option", { name: "beta-repo" })).toBeInTheDocument(),
    );
    expect(screen.getByRole("button", { name: "Next catalog page" })).toBeDisabled();
  });

  it("shows loading state while catalog is being fetched", async () => {
    let resolveCatalog!: (v: unknown) => void;
    const catalogPromise = new Promise((resolve) => {
      resolveCatalog = resolve;
    });

    const client = {
      get: vi.fn(async (path: string) => {
        if (path.includes("/catalog")) return catalogPromise;
        return { data: {}, error: null, truth: freshTruth };
      }),
    } as unknown as EshuApiClient;

    render(<TopologyPage client={client} model={emptyModel()} onOpenService={vi.fn()} />);

    expect(screen.getByText("loading")).toBeInTheDocument();

    resolveCatalog(
      catalogEnvelope([
        { id: "repo-gamma", name: "gamma-service" },
        { id: "repo-delta", name: "delta-service" },
      ]),
    );
    await waitFor(() =>
      expect(screen.getByRole("option", { name: "gamma-service" })).toBeInTheDocument(),
    );
  });

  it("mounts inactive tabs lazily with zero requests until activated and supports keyboard tab navigation", async () => {
    const get = vi.fn(async (path: string, _options?: { readonly signal?: AbortSignal }) => {
      if (path.includes("/story")) return storyEnvelope("alpha-service");
      if (path.includes("/context")) return contextEnvelope("alpha-service", 55);
      return { data: {}, error: null, truth: freshTruth };
    });
    const post = vi.fn(
      async (_path: string, body?: unknown, _options?: { readonly signal?: AbortSignal }) => ({
        data: demoServiceDerive(body).data,
        error: null,
        truth: { ...freshTruth, capability: "visualization.packet_derivation" },
      }),
    );
    const client = { get, post } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/topology?tab=network&service=alpha-service"]}>
        <TopologyPage client={client} model={modelWithServices()} onOpenService={vi.fn()} />
      </MemoryRouter>,
    );

    // Tab 2 (network) only requests /context — ZERO /story or /visualizations/derive requests while inactive.
    expect(await screen.findByTestId("topology-network-tab")).toBeInTheDocument();
    await waitFor(() => expect(screen.getByText("alpha-service.example.test")).toBeInTheDocument());
    expect(get.mock.calls.some(([p]) => String(p).includes("/story"))).toBe(false);
    expect(get.mock.calls.some(([p]) => String(p).includes("/context"))).toBe(true);
    expect(post).not.toHaveBeenCalled();

    // 2-hop client pagination on Runtime platforms (50 shipped of 55 total)
    fireEvent.click(screen.getByRole("button", { name: /Runtime platforms/ }));
    expect(await screen.findByText("Showing 1–25 of 50")).toBeInTheDocument();
    expect(screen.getByTestId("topology-network-trunc")).toHaveTextContent(/Server cap \(50 rows/);
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("Showing 26–50 of 50")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Previous" }));
    expect(await screen.findByText("Showing 1–25 of 50")).toBeInTheDocument();

    // Keyboard ArrowRight switches to Tab 3 (Dependencies) and triggers its lazy fetch
    const networkTab = screen.getByRole("tab", { name: "Network Paths & Entrypoints" });
    fireEvent.keyDown(networkTab, { key: "ArrowRight" });
    expect(await screen.findByTestId("topology-dependencies-tab")).toBeInTheDocument();
    await waitFor(() => expect(screen.getByText("platform-gitops")).toBeInTheDocument());
    expect(get.mock.calls.some(([p]) => String(p).includes("/story"))).toBe(true);
    expect(post).not.toHaveBeenCalled();
    expect(
      screen.getByRole("link", { name: "Repository source for platform-gitops" }),
    ).toHaveAttribute("href", "/repositories/repo%3Aplatform-gitops/source");
    expect(screen.queryByRole("link", { name: "Service story for platform-gitops" })).toBeNull();

    // Home jumps back to Tab 1 (Canvas), End jumps to Tab 4 (Derived Lanes) and calls /visualizations/derive
    const depsTab = screen.getByRole("tab", { name: "Upstream & Downstream Dependencies" });
    fireEvent.keyDown(depsTab, { key: "Home" });
    expect(await screen.findByTestId("topology-canvas-tab")).toBeInTheDocument();
    const canvasTab = screen.getByRole("tab", { name: "Service Topology Canvas" });
    fireEvent.keyDown(canvasTab, { key: "End" });
    expect(await screen.findByTestId("topology-derived-tab")).toBeInTheDocument();
    expect(await screen.findByTestId("topology-derived-table")).toBeInTheDocument();
    const deriveCall = post.mock.calls[0];
    expect(deriveCall?.[0]).toBe("/api/v0/visualizations/derive");
    expect(deriveCall?.[1]).toEqual(expect.objectContaining({ view: "service_story" }));
    expect((deriveCall?.[2] as { signal?: AbortSignal } | undefined)?.signal).toBeInstanceOf(
      AbortSignal,
    );
    expect(screen.getByText("platform-gitops")).toBeInTheDocument();
  });

  it("clears stale rows on error and recovers cleanly on Retry", async () => {
    let failNext = false;
    const client = {
      get: vi.fn(async (path: string) => {
        if (failNext) {
          throw new Error("backend_unavailable: context store restarting");
        }
        if (path.includes("/context")) return contextEnvelope("beta-service", 4);
        return storyEnvelope("beta-service");
      }),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/topology?tab=network&service=alpha-service"]}>
        <TopologyPage client={client} model={modelWithServices()} onOpenService={vi.fn()} />
      </MemoryRouter>,
    );

    expect(await screen.findByText("beta-service.example.test")).toBeInTheDocument();

    // Switch service while backend fails: stale rows must disappear and alert + Retry appear.
    failNext = true;
    fireEvent.change(screen.getByLabelText("Service"), { target: { value: "beta-service" } });
    expect(await screen.findByRole("alert")).toHaveTextContent(/context store restarting/);
    expect(screen.queryByTestId("topology-network-table")).not.toBeInTheDocument();

    // Recover via Retry button
    failNext = false;
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByTestId("topology-network-table")).toBeInTheDocument();
    expect(screen.getByText("beta-service.example.test")).toBeInTheDocument();
  });
});
