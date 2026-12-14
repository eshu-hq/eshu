// Router-free rendering for the /repositories workbench (#12804): the page and
// every link it can mount (dependency tile, group cards, detail panel actions,
// language drilldown rows) must render outside a <Router>, falling back to
// plain anchors, as FindingsPage and CatalogPage already do.
import { fireEvent, render, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { RepositoriesPage } from "./RepositoriesPage";
import type { EshuApiClient } from "../api/client";
import type { RepoListItem } from "../api/repoCatalog";
import { demoModel } from "../console/demoModel";
import type { RepositoryCatalogState } from "../repositoryCatalogLifecycle";
import { repositoryWorkbenchClient } from "../test/repositoryWorkbenchClient";

function repo(index: number): RepoListItem {
  return {
    id: `repository:repo-${index}`,
    name: `repo-${index}`,
    repoSlug: `sample/repo-${index}`,
    remoteUrl: "",
    isDependency: index % 2 === 0,
    groupKey: "sample",
    groupSource: "repo_slug_namespace",
    groupTruth: "derived",
    groupKind: "source",
    groupReason: "synthetic fixture",
  };
}

const CATALOG: RepositoryCatalogState = {
  kind: "ready",
  completeness: "complete",
  repositories: [repo(1), repo(2), repo(3)],
  warning: "",
};

function statsClient(): EshuApiClient {
  return {
    get: async (path: string) => {
      const match = /repositories\/([^/]+)\/stats/.exec(path);
      if (!match) return { data: {}, error: null, truth: null };
      const id = decodeURIComponent(match[1] ?? "");
      return {
        data: { repository: { id, name: id }, file_count: 7, entity_count: 7 },
        error: null,
        truth: null,
      };
    },
  } as unknown as EshuApiClient;
}

describe("RepositoriesPage outside a Router", () => {
  it("renders the directory, grouped view, and detail links as plain anchors", async () => {
    const { container } = render(
      <RepositoriesPage client={statsClient()} model={demoModel} repositoryCatalog={CATALOG} />,
    );
    expect(await screen.findByText("3 repositories")).toBeInTheDocument();
    const tile = screen.getByLabelText("View dependency chains in the Dependencies view");
    expect(tile.tagName).toBe("A");
    expect(tile).toHaveAttribute("href", "/dependencies");

    const table = container.querySelector(".repo-table") as HTMLElement;
    fireEvent.click(within(table).getByText("repo-1").closest("tr") as HTMLElement);
    const browse = await screen.findByText("Browse source →");
    expect(browse.closest("a")).toHaveAttribute(
      "href",
      `/repositories/${encodeURIComponent("repository:repo-1")}/source`,
    );

    fireEvent.click(screen.getByRole("button", { name: "Grouped" }));
    const chips = container.querySelectorAll("a.repo-chip");
    expect(chips.length).toBeGreaterThan(0);
  });

  it("switches tabs with local state and renders language drilldown anchors", async () => {
    const fake = repositoryWorkbenchClient();
    render(<RepositoriesPage client={fake.client} model={demoModel} repositoryCatalog={CATALOG} />);
    fireEvent.click(screen.getByRole("tab", { name: "Language Inventory" }));
    expect(await screen.findByTestId("repositories-languages-tab")).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Language Inventory" })).toHaveAttribute(
      "aria-selected",
      "true",
    );

    fireEvent.click(await screen.findByRole("button", { name: "typescript" }));
    const links = await screen.findAllByRole("link");
    const drilldown = links.filter((link) =>
      (link.getAttribute("href") ?? "").endsWith("/source?language=typescript"),
    );
    expect(drilldown.length).toBeGreaterThan(0);
  });
});
