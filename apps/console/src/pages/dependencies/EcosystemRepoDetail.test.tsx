import { fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";

import { chainsSelector, EcosystemRepoDetail } from "./EcosystemRepoDetail";
import type { EcosystemRepository } from "../../api/eshuEcosystemGraph";

function repo(partial: Partial<EcosystemRepository> & { name: string }): EcosystemRepository {
  return {
    id: "",
    repoSlug: "",
    fileCount: null,
    entityCount: null,
    languages: [],
    entityTypes: [],
    dependencies: [],
    edges: [],
    ...partial,
  };
}

function renderDetail(selected: EcosystemRepository, repos: EcosystemRepository[]) {
  const onSelect = vi.fn();
  const onOpenChains = vi.fn();
  render(
    <MemoryRouter>
      <EcosystemRepoDetail
        repo={selected}
        repos={repos}
        incoming={[]}
        onSelect={onSelect}
        onOpenChains={onOpenChains}
      />
    </MemoryRouter>,
  );
  return { onSelect, onOpenChains };
}

describe("EcosystemRepoDetail", () => {
  it("renders summaries and badges only when the server sent them", () => {
    const withSummary = repo({
      name: "api",
      fileCount: 12,
      entityCount: 0,
      languages: ["go"],
      entityTypes: ["Function"],
    });
    renderDetail(withSummary, [withSummary]);
    expect(screen.getByText("Files").nextSibling).toHaveTextContent("12");
    expect(screen.getByText("Entities").nextSibling).toHaveTextContent("0");
    expect(screen.getByText("go")).toBeInTheDocument();
    expect(screen.getByText("Function")).toBeInTheDocument();
    expect(screen.getByText("No repository in this graph depends on api.")).toBeInTheDocument();
  });

  it("omits the summary block when counts are absent", () => {
    const bare = repo({ name: "bare" });
    renderDetail(bare, [bare]);
    expect(screen.queryByText("Files")).not.toBeInTheDocument();
    expect(screen.getByText("No outgoing cross-repo edges in this graph.")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Browse source →" })).not.toBeInTheDocument();
  });

  it("renders an out-of-graph target as text but still links it by target id", () => {
    const api = repo({
      id: "repository:api",
      name: "api",
      edges: [
        {
          target: "outside",
          targetId: "repository:outside",
          verb: "DEPENDS_ON",
          sourceTool: "helm",
        },
      ],
    });
    const { onSelect } = renderDetail(api, [api]);
    expect(
      screen.queryByRole("button", { name: "Show outside in the graph" }),
    ).not.toBeInTheDocument();
    expect(screen.getByText("outside")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Browse outside source →" })).toHaveAttribute(
      "href",
      "/repositories/repository%3Aoutside/source",
    );
    expect(onSelect).not.toHaveBeenCalled();
  });

  it("pivots to an in-graph target by its stable key", () => {
    const infra = repo({ name: "infra" });
    const api = repo({
      name: "api",
      edges: [{ target: "infra", targetId: "", verb: "DEPENDS_ON", sourceTool: "terraform" }],
    });
    const { onSelect } = renderDetail(api, [api, infra]);
    fireEvent.click(screen.getByRole("button", { name: "Show infra in the graph" }));
    expect(onSelect).toHaveBeenCalledWith("infra");
  });

  it("chooses the chain selector by id, then slug, then name", () => {
    expect(chainsSelector(repo({ name: "a", id: "repository:a", repoSlug: "s/a" }))).toBe(
      "repository:a",
    );
    expect(chainsSelector(repo({ name: "a", repoSlug: "s/a" }))).toBe("s/a");
    expect(chainsSelector(repo({ name: "a" }))).toBe("a");
  });
});
