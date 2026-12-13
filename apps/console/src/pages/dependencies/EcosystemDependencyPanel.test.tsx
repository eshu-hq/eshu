import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";

import EcosystemDependencyPanel, { ecosystemEmptyMessage } from "./EcosystemDependencyPanel";
import type { EshuApiClient } from "../../api/client";

const truth = {
  profile: "production",
  level: "exact",
  capability: "platform_impact.context_overview",
  basis: "authoritative_graph",
  freshness: { state: "fresh" },
};

// New-server shape: repository ids and edge target ids are present.
function graph(scope: string, truncated = false) {
  return {
    data: {
      org: "sample",
      generated_at: "2026-12-12T00:00:00Z",
      scope,
      total_repos: 3,
      truncated,
      repositories: [
        {
          id: "repository:api",
          name: "api",
          repo_slug: "sample/api",
          file_count: 40,
          entity_count: 310,
          languages: ["go", "yaml"],
          entity_types: ["Function"],
          dependencies: ["infra"],
          edges: [
            {
              target: "infra",
              target_id: "repository:infra",
              verb: "PROVISIONS_PLATFORM",
              source_tool: "terraform",
            },
          ],
        },
        {
          id: "repository:worker",
          name: "worker",
          repo_slug: "sample/worker",
          dependencies: ["infra"],
          edges: [
            {
              target: "infra",
              target_id: "repository:infra",
              verb: "SATISFIED_BY",
              source_tool: "crossplane",
            },
          ],
        },
        {
          id: "repository:infra",
          name: "infra",
          repo_slug: "sample/infra",
          dependencies: [],
          edges: [],
        },
      ],
    },
    error: null,
    truth,
  };
}

function renderPanel(client?: EshuApiClient) {
  const onOpenChains = vi.fn();
  render(
    <MemoryRouter>
      <EcosystemDependencyPanel client={client} onOpenChains={onOpenChains} />
    </MemoryRouter>,
  );
  return onOpenChains;
}

function workbench() {
  return within(screen.getByLabelText("Repository dependency workbench"));
}

describe("EcosystemDependencyPanel", () => {
  it("loads the connected scope and summarizes repositories, edges, and dependents", async () => {
    const paths: string[] = [];
    const client = {
      get: async (path: string) => {
        paths.push(path);
        return graph("connected");
      },
    } as unknown as EshuApiClient;
    renderPanel(client);

    expect(await workbench().findByRole("button", { name: "api" })).toBeInTheDocument();
    expect(paths[0]).toBe(
      "/api/v0/ecosystem/dependency-graph?scope=connected&include_summaries=true&limit=500",
    );
    expect(screen.getByText("3 / 3")).toBeInTheDocument();
    expect(screen.getByText("Cross-repo edges").closest(".stat-tile")).toHaveTextContent(
      "Cross-repo edges2typed outgoing edges",
    );
    expect(screen.getByText("Depended on").closest(".stat-tile")).toHaveTextContent(
      "Depended on1repos with a dependent",
    );
    expect(screen.getByRole("button", { name: "Connected" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    expect(screen.getByTitle("Truth: exact")).toBeInTheDocument();
    // infra has two dependents and no outgoing edges.
    const infraRow = workbench().getByRole("button", { name: "infra" }).closest("tr");
    expect(infraRow).toHaveTextContent("infra" + "sample/infra" + "02");
  });

  it("shows outgoing edges, incoming dependents, and pivots between them", async () => {
    const client = { get: async () => graph("connected") } as unknown as EshuApiClient;
    const onOpenChains = renderPanel(client);

    fireEvent.click(await workbench().findByRole("button", { name: "api" }));
    expect(screen.getByText("Outgoing dependencies (1)")).toBeInTheDocument();
    expect(screen.getByText("PROVISIONS_PLATFORM")).toBeInTheDocument();
    expect(screen.getAllByText("terraform").length).toBeGreaterThan(0);
    expect(screen.getByRole("link", { name: "Browse infra source →" })).toHaveAttribute(
      "href",
      "/repositories/repository%3Ainfra/source",
    );
    expect(screen.getByRole("link", { name: "Browse source →" })).toHaveAttribute(
      "href",
      "/repositories/repository%3Aapi/source",
    );

    fireEvent.click(screen.getByRole("button", { name: "Show infra in the graph" }));
    expect(screen.getByText("Incoming dependents (2)")).toBeInTheDocument();
    expect(screen.getByText("SATISFIED_BY")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Show worker in the graph" }));
    expect(screen.getByText("Outgoing dependencies (1)")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "View package chains →" }));
    expect(onOpenChains).toHaveBeenCalledWith("repository:worker");
  });

  it("clears the selection when the filter hides it and keeps it when it still matches", async () => {
    const client = { get: async () => graph("connected") } as unknown as EshuApiClient;
    renderPanel(client);
    fireEvent.click(await workbench().findByRole("button", { name: "api" }));
    const filter = screen.getByLabelText("Filter repositories, edges, or tools");

    fireEvent.change(filter, { target: { value: "terraform" } });
    expect(screen.getByText("Outgoing dependencies (1)")).toBeInTheDocument();
    fireEvent.change(filter, { target: { value: "crossplane" } });
    expect(screen.queryByText(/Outgoing dependencies/)).not.toBeInTheDocument();
    expect(screen.getByText(/Select a repository/)).toBeInTheDocument();
    fireEvent.change(filter, { target: { value: "nothing-matches" } });
    expect(
      screen.getByText('No repositories in this scope match "nothing-matches".'),
    ).toBeInTheDocument();
  });

  it("drops a stale scope response that lands after switching scope", async () => {
    const calls: { path: string; resolve: (v: unknown) => void }[] = [];
    const client = {
      get: (path: string) => new Promise((resolve) => calls.push({ path, resolve })),
    } as unknown as EshuApiClient;
    renderPanel(client);
    await waitFor(() => expect(calls).toHaveLength(1));

    fireEvent.click(screen.getByRole("button", { name: "Platform / IaC" }));
    await waitFor(() => expect(calls).toHaveLength(2));
    expect(calls[1].path).toContain("scope=platform");
    calls[1].resolve({
      data: {
        scope: "platform",
        total_repos: 1,
        truncated: false,
        repositories: [{ name: "gitops", edges: [] }],
      },
      error: null,
      truth,
    });
    expect(await workbench().findByRole("button", { name: "gitops" })).toBeInTheDocument();

    calls[0].resolve(graph("connected"));
    await Promise.resolve();
    expect(workbench().queryByRole("button", { name: "api" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Platform / IaC" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
  });

  it("pivots by name on an older server without ids and omits id-based links", async () => {
    const client = {
      get: async () => ({
        data: {
          scope: "connected",
          total_repos: 2,
          truncated: false,
          repositories: [
            {
              name: "api",
              repo_slug: "sample/api",
              edges: [{ target: "infra", verb: "DEPLOYS_FROM", source_tool: "argocd" }],
            },
            { name: "infra", repo_slug: "sample/infra", edges: [] },
          ],
        },
        error: null,
        truth,
      }),
    } as unknown as EshuApiClient;
    const onOpenChains = renderPanel(client);

    fireEvent.click(await workbench().findByRole("button", { name: "api" }));
    expect(screen.queryByRole("link", { name: /source/ })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Show infra in the graph" }));
    expect(screen.getByText("Incoming dependents (1)")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "View package chains →" }));
    expect(onOpenChains).toHaveBeenCalledWith("sample/infra");
  });

  it("labels a truncated graph honestly", async () => {
    const client = { get: async () => graph("connected", true) } as unknown as EshuApiClient;
    renderPanel(client);
    expect(await screen.findByText(/hit a server bound/)).toHaveAttribute("role", "status");
    expect(screen.getByText("graph truncated by server cap")).toBeInTheDocument();
  });

  it("shows the error envelope text and the empty scope message", async () => {
    const failing = {
      get: async () => ({
        data: null,
        error: { code: "unsupported_capability", message: "x" },
        truth: null,
      }),
    } as unknown as EshuApiClient;
    renderPanel(failing);
    expect(await screen.findByText(/Failed to load: unsupported_capability/)).toBeInTheDocument();
  });

  it("renders the empty connected scope without inventing rows", async () => {
    const client = {
      get: async () => ({
        data: { scope: "connected", total_repos: 0, truncated: false, repositories: [] },
        error: null,
        truth,
      }),
    } as unknown as EshuApiClient;
    renderPanel(client);
    expect(
      await screen.findByText("No repositories with verified cross-repo edges in this scope yet."),
    ).toBeInTheDocument();
  });

  it("renders the unavailable state without a client", () => {
    renderPanel(undefined);
    expect(screen.getByText("Dependency graph unavailable from this source.")).toBeInTheDocument();
  });
});

describe("ecosystemEmptyMessage", () => {
  it("explains each scope", () => {
    expect(ecosystemEmptyMessage("platform", false, "")).toMatch(/Crossplane evidence/);
    expect(ecosystemEmptyMessage("all", false, "")).toMatch(/visible to this session/);
    expect(ecosystemEmptyMessage("connected", true, " q ")).toBe(
      'No repositories in this scope match "q".',
    );
  });
});
