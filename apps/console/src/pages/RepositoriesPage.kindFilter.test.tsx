// Kind filter (All / Source / Dependencies) on the Repositories page, plus the
// Table detail panel wiring (issue #12647).
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { RepositoriesPage } from "./RepositoriesPage";
import type { EshuApiClient } from "../api/client";
import { demoModel } from "../console/demoModel";

function repo(id: string, group: string, isDependency: boolean): Record<string, unknown> {
  return {
    id: `repository:${id}`,
    name: id,
    repo_slug: `${group.toLowerCase()}/${id}`,
    is_dependency: isDependency,
    group_key: group,
    group_source: "repo_slug_namespace",
    group_truth: "derived",
    group_kind: isDependency ? "dependency" : "source",
    group_reason: "derived from repository slug namespace",
  };
}

function makeClient(repositories: readonly Record<string, unknown>[]): EshuApiClient {
  return {
    get: async (path: string) => {
      if (path.includes("/repositories?")) {
        return { data: { repositories }, error: null, truth: null };
      }
      if (path.endsWith("/stats")) {
        return {
          data: {
            repository: { name: "payments-api" },
            file_count: 12,
            entity_count: 34,
            languages: ["go"],
            entity_types: [],
            coverage: { source_backend: "content_store" },
          },
          error: null,
          truth: null,
        };
      }
      if (path.endsWith("/story")) {
        return {
          data: {
            story: "payments-api settles card payments.",
            deployment_overview: { workloads: ["payments-api-svc"], platforms: ["eks"] },
          },
          error: null,
          truth: null,
        };
      }
      return { data: {}, error: null, truth: null };
    },
  } as unknown as EshuApiClient;
}

const FIXTURE = [
  repo("payments-api", "Platform", false),
  repo("billing-api", "Platform", false),
  repo("shared-lib", "Platform", true),
  repo("logging-lib", "Libraries", true),
];

describe("RepositoriesPage kind filter", () => {
  it("shows live counts and isolates source or dependency repositories in Groups", async () => {
    render(<RepositoriesPage client={makeClient(FIXTURE)} model={demoModel} />, {
      wrapper: MemoryRouter,
    });
    await screen.findByLabelText("Repository grid workbench");
    fireEvent.click(screen.getByRole("button", { name: "Grouped" }));
    fireEvent.change(screen.getByLabelText("Group repositories by"), {
      target: { value: "cluster" },
    });
    const workbench = screen.getByLabelText("Repository group workbench");
    const kinds = screen.getByRole("group", { name: "Repository kind" });
    expect(within(kinds).getByRole("button", { name: /^All\s*4$/ })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    expect(within(kinds).getByRole("button", { name: /^Source\s*2$/ })).toBeInTheDocument();
    expect(within(kinds).getByRole("button", { name: /^Dependencies\s*2$/ })).toBeInTheDocument();

    fireEvent.click(within(kinds).getByRole("button", { name: /^Dependencies/ }));
    expect(within(workbench).getByText("shared-lib")).toBeInTheDocument();
    expect(within(workbench).getByText("logging-lib")).toBeInTheDocument();
    expect(within(workbench).queryByText("payments-api")).not.toBeInTheDocument();
    expect(within(kinds).getByRole("button", { name: /^Dependencies/ })).toHaveAttribute(
      "aria-pressed",
      "true",
    );

    fireEvent.click(within(kinds).getByRole("button", { name: /^Source/ }));
    expect(within(workbench).getByText("payments-api")).toBeInTheDocument();
    expect(within(workbench).queryByText("shared-lib")).not.toBeInTheDocument();
    // The Libraries group only holds a dependency, so it disappears entirely.
    expect(within(workbench).queryByText("Libraries")).not.toBeInTheDocument();

    fireEvent.click(within(kinds).getByRole("button", { name: /^All/ }));
    expect(within(workbench).getByText("logging-lib")).toBeInTheDocument();
  });

  it("recomputes kind counts from the search-filtered set", async () => {
    render(<RepositoriesPage client={makeClient(FIXTURE)} model={demoModel} />, {
      wrapper: MemoryRouter,
    });
    await screen.findByLabelText("Repository grid workbench");
    fireEvent.change(screen.getByLabelText("Find a repository or group"), {
      target: { value: "-lib" },
    });
    const kinds = screen.getByRole("group", { name: "Repository kind" });
    expect(within(kinds).getByRole("button", { name: /^All\s*2$/ })).toBeInTheDocument();
    expect(within(kinds).getByRole("button", { name: /^Source\s*0$/ })).toBeInTheDocument();
    expect(within(kinds).getByRole("button", { name: /^Dependencies\s*2$/ })).toBeInTheDocument();
  });

  it("reports a filter mismatch instead of claiming the source is empty", async () => {
    render(
      <RepositoriesPage
        client={makeClient([repo("shared-lib", "Platform", true)])}
        model={demoModel}
      />,
      { wrapper: MemoryRouter },
    );
    await screen.findByLabelText("Repository grid workbench");
    fireEvent.click(screen.getByRole("button", { name: /^Source/ }));
    expect(
      screen.getByText("No repositories match the current search or kind filter."),
    ).toBeInTheDocument();
  });

  it("applies the kind filter to the Table rows and counts", async () => {
    render(<RepositoriesPage client={makeClient(FIXTURE)} model={demoModel} />, {
      wrapper: MemoryRouter,
    });
    const grid = await screen.findByLabelText("Repository grid workbench");
    expect(within(grid).getByText("4 repositories")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /^Dependencies/ }));
    expect(within(grid).getByText("2 repositories")).toBeInTheDocument();
    expect(within(grid).getByText("logging-lib")).toBeInTheDocument();
    expect(within(grid).queryByText("billing-api")).not.toBeInTheDocument();
  });
});

describe("RepositoriesPage table detail panel", () => {
  it("opens the service drawer from a workload chip and links to the code graph", async () => {
    const onOpenService = vi.fn();
    render(
      <RepositoriesPage
        client={makeClient(FIXTURE)}
        model={demoModel}
        onOpenService={onOpenService}
      />,
      { wrapper: MemoryRouter },
    );
    const grid = await screen.findByLabelText("Repository grid workbench");
    fireEvent.click(within(grid).getByText("payments-api"));

    expect(await screen.findByText("payments-api settles card payments.")).toBeInTheDocument();
    fireEvent.click(await screen.findByRole("button", { name: "Open service payments-api-svc" }));
    expect(onOpenService).toHaveBeenCalledWith("payments-api-svc");
    await waitFor(() =>
      expect(screen.getByRole("link", { name: /Code graph/ })).toHaveAttribute(
        "href",
        "/code-graph",
      ),
    );
  });

  it("clears the Table detail selection when a kind filter hides the selected repository", async () => {
    render(<RepositoriesPage client={makeClient(FIXTURE)} model={demoModel} />, {
      wrapper: MemoryRouter,
    });
    const grid = await screen.findByLabelText("Repository grid workbench");
    fireEvent.click(within(grid).getByText("payments-api"));
    expect(await screen.findByText("payments-api settles card payments.")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /^Dependencies/ }));
    expect(screen.queryByText("payments-api settles card payments.")).not.toBeInTheDocument();
    expect(screen.getByText("Select a repository to see its stats and story.")).toBeInTheDocument();

    // Returning to All does not unexpectedly reopen the cleared selection.
    fireEvent.click(screen.getByRole("button", { name: /^All/ }));
    expect(screen.getByText("Select a repository to see its stats and story.")).toBeInTheDocument();
  });

  it("prefers the selected row name over the opaque id when detail is unavailable", async () => {
    const client = {
      get: async (path: string) => {
        if (path.includes("/repositories?")) {
          return { data: { repositories: FIXTURE }, error: null, truth: null };
        }
        throw new Error("stats down");
      },
    } as unknown as EshuApiClient;
    render(<RepositoriesPage client={client} model={demoModel} />, { wrapper: MemoryRouter });
    const grid = await screen.findByLabelText("Repository grid workbench");
    fireEvent.click(within(grid).getByText("payments-api"));
    expect(
      await screen.findByText("Repository detail unavailable from this source."),
    ).toBeInTheDocument();
    const detailPanel = screen.getByText("Repository detail").closest(".panel") as HTMLElement;
    expect(within(detailPanel).getByText("payments-api")).toBeInTheDocument();
    expect(within(detailPanel).queryByText("repository:payments-api")).not.toBeInTheDocument();
  });

  it("updates the detail header to the newly selected repository while its detail loads", async () => {
    let resolveBilling!: (value: unknown) => void;
    const baseClient = makeClient(FIXTURE);
    const client = {
      get: async (path: string) => {
        if (path.includes("billing-api") && path.endsWith("/stats")) {
          return new Promise((resolve) => {
            resolveBilling = resolve;
          });
        }
        return baseClient.get(path);
      },
    } as unknown as EshuApiClient;

    render(<RepositoriesPage client={client} model={demoModel} />, { wrapper: MemoryRouter });
    const grid = await screen.findByLabelText("Repository grid workbench");

    fireEvent.click(within(grid).getByText("payments-api"));
    expect(await screen.findByText("payments-api settles card payments.")).toBeInTheDocument();

    fireEvent.click(within(grid).getByText("billing-api"));
    const detailPanel = screen.getByText("Repository detail").closest(".panel") as HTMLElement;
    expect(within(detailPanel).getByText("billing-api")).toBeInTheDocument();
    expect(within(detailPanel).queryByText("payments-api")).not.toBeInTheDocument();
    expect(within(detailPanel).getByText("Loading detail…")).toBeInTheDocument();

    resolveBilling({
      data: {
        repository: { name: "billing-api" },
        file_count: 5,
        entity_count: 9,
        languages: ["go"],
        entity_types: [],
        coverage: { source_backend: "content_store" },
      },
      error: null,
      truth: null,
    });
    expect(await within(detailPanel).findByText("billing-api")).toBeInTheDocument();
  });

  it("counts a multi-platform repo once in Table/tiles/pills while placing it in both Platform cards", async () => {
    const multiRepo = {
      ...repo("hybrid-svc", "Platform", false),
      role: "service",
      platforms: ["eks", "ecs"],
    };
    render(<RepositoriesPage client={makeClient([multiRepo])} model={demoModel} />, {
      wrapper: MemoryRouter,
    });
    const grid = await screen.findByLabelText("Repository grid workbench");
    expect(within(grid).getByText("1 repositories")).toBeInTheDocument();
    const kinds = screen.getByRole("group", { name: "Repository kind" });
    expect(within(kinds).getByRole("button", { name: /^All\s*1$/ })).toBeInTheDocument();
    expect(within(kinds).getByRole("button", { name: /^Source\s*1$/ })).toBeInTheDocument();

    const tableBtn = screen.getByRole("button", { name: "Table" });
    const groupedBtn = screen.getByRole("button", { name: "Grouped" });
    expect(tableBtn).toHaveAttribute("aria-pressed", "true");
    expect(groupedBtn).toHaveAttribute("aria-pressed", "false");

    fireEvent.click(groupedBtn);
    expect(groupedBtn).toHaveAttribute("aria-pressed", "true");
    fireEvent.change(screen.getByLabelText("Group repositories by"), {
      target: { value: "platform" },
    });
    const groupWorkbench = await screen.findByLabelText("Repository group workbench");
    expect(within(groupWorkbench).getByRole("heading", { name: "EKS" })).toBeInTheDocument();
    expect(within(groupWorkbench).getByRole("heading", { name: "ECS" })).toBeInTheDocument();
    expect(within(groupWorkbench).getAllByText("hybrid-svc")).toHaveLength(2);
    // Pills still count the repo once even while Platform grouping displays it twice.
    expect(within(kinds).getByRole("button", { name: /^All\s*1$/ })).toBeInTheDocument();
  });

  it("shows an explicit placeholder instead of zero when server omits role metadata", async () => {
    render(<RepositoriesPage client={makeClient(FIXTURE)} model={demoModel} />, {
      wrapper: MemoryRouter,
    });
    await screen.findByLabelText("Repository grid workbench");
    expect(screen.getAllByText("role metadata unavailable")).toHaveLength(2);
  });
});
