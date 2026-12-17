import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router";

import { activeTab, DependenciesPage } from "./DependenciesPage";
import type { EshuApiClient } from "../api/client";

const truth = {
  profile: "production",
  level: "exact",
  capability: "e2e",
  basis: "authoritative_graph",
  freshness: { state: "fresh" },
};

function ok(data: unknown) {
  return { data, error: null, truth };
}

const graphEnvelope = ok({
  scope: "connected",
  total_repos: 2,
  truncated: false,
  repositories: [
    {
      id: "repository:api",
      name: "api",
      repo_slug: "sample/api",
      edges: [
        { target: "infra", target_id: "repository:infra", verb: "DEPENDS_ON", source_tool: "helm" },
      ],
    },
    { id: "repository:infra", name: "infra", repo_slug: "sample/infra", edges: [] },
  ],
});

const forwardEnvelope = ok({
  dependencies: [
    {
      direction: "forward",
      anchor_package: "@eshu/core",
      anchor_package_id: "npm://r/@eshu/core",
      declaring_version: "1.0.0",
      related_package: "left-pad",
      related_package_id: "npm://r/left-pad",
      related_ecosystem: "npm",
      dependency_range: "^1.3.0",
      dependency_type: "runtime",
      optional: false,
      edge_id: "edge-1",
    },
  ],
  direction: "forward",
  truncated: false,
});

const chainEnvelope = ok({
  chains: [
    {
      consumer_repository_id: "repo-consumer",
      package_id: "pkg:npm://registry.example/team-api",
      package_name: "@sample/team-api",
      ecosystem: "npm",
      dependency_range: "^1.2.0",
      consumption_correlation_id: "consume-1",
      ambiguous: false,
      publishers: [
        {
          correlation_id: "publish-1",
          repository_id: "repo-publisher",
          repository_name: "team-api",
          provenance_only: true,
        },
      ],
    },
  ],
  repository_id: "repo-consumer",
  truncated: false,
});

function routingClient(paths: string[] = []): EshuApiClient {
  return {
    get: async (path: string) => {
      paths.push(path);
      if (path.includes("/ecosystem/dependency-graph")) return graphEnvelope;
      if (path.includes("/dependency-chains")) return chainEnvelope;
      return forwardEnvelope;
    },
  } as unknown as EshuApiClient;
}

function LocationProbe(): React.JSX.Element {
  const location = useLocation();
  return <output data-testid="location">{`${location.pathname}${location.search}`}</output>;
}

function renderPage(client: EshuApiClient | undefined, entry = "/dependencies") {
  return render(
    <MemoryRouter initialEntries={[entry]}>
      <DependenciesPage client={client} />
      <LocationProbe />
    </MemoryRouter>,
  );
}

// expectLocation waits for a navigation to commit: tab switches are router
// transitions that hold the old view until the lazy panel chunk loads.
async function expectLocation(path: string): Promise<void> {
  await waitFor(() => expect(screen.getByTestId("location").textContent).toBe(path));
}

describe("activeTab", () => {
  it("derives the tab from the URL with repo forcing chains", () => {
    expect(activeTab(new URLSearchParams(""))).toBe("graph");
    expect(activeTab(new URLSearchParams("tab=packages"))).toBe("packages");
    expect(activeTab(new URLSearchParams("tab=chains"))).toBe("chains");
    expect(activeTab(new URLSearchParams("tab=bogus"))).toBe("graph");
    expect(activeTab(new URLSearchParams("tab=packages&repo=r1"))).toBe("chains");
    expect(activeTab(new URLSearchParams("repo=%20%20"))).toBe("graph");
  });
});

describe("DependenciesPage", () => {
  it("opens on the Repository Graph tab with operator copy and no raw endpoint paths", async () => {
    const paths: string[] = [];
    renderPage(routingClient(paths));

    const graphTab = screen.getByRole("tab", { name: "Repository Graph" });
    expect(graphTab).toHaveAttribute("aria-selected", "true");
    expect(screen.getByRole("tablist", { name: "Dependency views" })).toBeInTheDocument();
    expect(
      await screen.findByRole("heading", { name: "Cross-repo dependency graph" }),
    ).toBeInTheDocument();
    expect(paths.some((path) => path.includes("/ecosystem/dependency-graph"))).toBe(true);
    expect(document.body.textContent).not.toMatch(/GET \/api\/v0/);
  });

  it("switches to Package Dependencies and back, updating the URL", async () => {
    renderPage(routingClient());
    fireEvent.click(screen.getByRole("tab", { name: "Package Dependencies" }));

    // The navigation commits once the lazy panel chunk has loaded.
    expect(await screen.findByRole("button", { name: "left-pad" })).toBeInTheDocument();
    await expectLocation("/dependencies?tab=packages");
    expect(screen.getByLabelText("Package graph workbench")).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Package Dependencies" })).toHaveAttribute(
      "aria-selected",
      "true",
    );

    fireEvent.click(screen.getByRole("tab", { name: "Repository Graph" }));
    await expectLocation("/dependencies");
  });

  it("deep-links ?repo= to Package Chains with the inferred publisher linked to source", async () => {
    const paths: string[] = [];
    renderPage(routingClient(paths), "/dependencies?repo=repo-consumer");

    expect(screen.getByRole("tab", { name: "Package Chains" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(await screen.findByRole("link", { name: "team-api" })).toHaveAttribute(
      "href",
      "/repositories/repo-publisher/source",
    );
    expect(screen.getByTitle("Truth: inferred")).toBeInTheDocument();
    expect(screen.getByLabelText("Repository")).toHaveValue("repo-consumer");
    expect(paths.find((path) => path.includes("dependency-chains"))).toContain(
      "repository_id=repo-consumer",
    );
  });

  it("clears the repo anchor when leaving chains and prompts on a bare chains tab", async () => {
    renderPage(routingClient(), "/dependencies?repo=repo-consumer");
    await screen.findByRole("link", { name: "team-api" });

    fireEvent.click(screen.getByRole("tab", { name: "Package Dependencies" }));
    await expectLocation("/dependencies?tab=packages");
    fireEvent.click(screen.getByRole("tab", { name: "Package Chains" }));
    await expectLocation("/dependencies?tab=chains");
    expect(
      await screen.findByText("Enter a repository to load its package-evidenced chains."),
    ).toBeInTheDocument();
  });

  it("switches repositories in place from the chains form", async () => {
    const paths: string[] = [];
    renderPage(routingClient(paths), "/dependencies?tab=chains");
    fireEvent.change(await screen.findByLabelText("Repository"), {
      target: { value: "repo-consumer" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Load chains" }));

    await expectLocation("/dependencies?tab=chains&repo=repo-consumer");
    expect(await screen.findByRole("link", { name: "team-api" })).toBeInTheDocument();
  });

  it("hands a selected graph repository to Package Chains", async () => {
    renderPage(routingClient());
    const workbench = within(await screen.findByLabelText("Repository dependency workbench"));
    fireEvent.click(await workbench.findByRole("button", { name: "api" }));
    fireEvent.click(screen.getByRole("button", { name: "View package chains →" }));

    await expectLocation("/dependencies?tab=chains&repo=repository%3Aapi");
    expect(await screen.findByLabelText("Repository")).toHaveValue("repository:api");
  });

  it("moves between tabs with the arrow, Home, and End keys", async () => {
    renderPage(routingClient());
    const graphTab = screen.getByRole("tab", { name: "Repository Graph" });
    await screen.findByLabelText("Repository dependency workbench");

    fireEvent.keyDown(graphTab, { key: "ArrowRight" });
    await expectLocation("/dependencies?tab=packages");
    await waitFor(() =>
      expect(screen.getByRole("tab", { name: "Package Dependencies" })).toHaveFocus(),
    );
    fireEvent.keyDown(screen.getByRole("tab", { name: "Package Dependencies" }), { key: "End" });
    await expectLocation("/dependencies?tab=chains");
    fireEvent.keyDown(screen.getByRole("tab", { name: "Package Chains" }), { key: "ArrowRight" });
    await expectLocation("/dependencies");
    fireEvent.keyDown(screen.getByRole("tab", { name: "Repository Graph" }), { key: "ArrowLeft" });
    await expectLocation("/dependencies?tab=chains");
    fireEvent.keyDown(screen.getByRole("tab", { name: "Package Chains" }), { key: "Home" });
    await expectLocation("/dependencies");
  });

  it("shows the lazy-panel spinner before the panel chunk resolves", () => {
    renderPage(routingClient());
    expect(screen.getByText("Services · Dependencies")).toBeInTheDocument();
    expect(screen.getAllByRole("status").length).toBeGreaterThan(0);
  });
});
