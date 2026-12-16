// pages/catalog/CatalogInventoryTab.test.tsx
import { fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router";
import { describe, expect, it } from "vitest";

import { createDemoApiClient } from "../../api/demoClient";
import { demoModel } from "../../console/demoModel";
import type { ConsoleModel, ServiceRow } from "../../console/types";
import { CatalogPage } from "../CatalogPage";

function makeServices(count: number, prefix: string, unlinkedFrom?: number): ServiceRow[] {
  return Array.from({ length: count }, (_, i) => {
    const unlinked = unlinkedFrom !== undefined && i >= unlinkedFrom;
    const padded = String(i).padStart(4, "0");
    return {
      id: `workload:${prefix}-${padded}`,
      name: unlinked ? `worker-${padded}` : `${prefix}-${padded}`,
      kind: unlinked ? "worker" : "service",
      repo: unlinked ? "" : `repo-${padded}`,
      repoId: unlinked ? undefined : `repository:r_${padded}/main`,
      environments: ["prod"],
      instanceCount: 1,
      ownershipStatus: unlinked ? "unlinked" : "owned",
      truth: "exact",
      freshness: "fresh",
    };
  });
}

function SearchProbe(): React.JSX.Element {
  const loc = useLocation();
  return <output data-testid="catalog-search">{loc.search}</output>;
}

describe("CatalogInventoryTab snapshot pagination and compact counts", () => {
  it("paginates large loaded snapshots to 50 rows per page and compacts >=1000 counts with fmt()", () => {
    const largeModel: ConsoleModel = {
      ...demoModel,
      source: "live",
      services: makeServices(1075, "svc", 1000),
    };

    render(<CatalogPage model={largeModel} />);

    expect(screen.getByText("1.1k entries")).toBeInTheDocument();
    expect(screen.getByText("1.0k owned · 75 unlinked")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "All 1.1k" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Services 1.0k" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Jobs & Workers 75" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Unlinked 75" })).toBeInTheDocument();

    const bodyRows = screen.getByRole("table").querySelectorAll("tbody tr");
    expect(bodyRows).toHaveLength(50);
    expect(screen.getByText("svc-0000")).toBeInTheDocument();
    expect(screen.queryByText("svc-0050")).not.toBeInTheDocument();
    expect(screen.getByText("Page 1 of 22 · showing 1–50 of 1.1k entries")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Previous" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Next" })).toBeEnabled();

    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(screen.getByText("svc-0050")).toBeInTheDocument();
    expect(screen.queryByText("svc-0000")).not.toBeInTheDocument();
    expect(screen.getByText("Page 2 of 22 · showing 51–100 of 1.1k entries")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Previous" })).toBeEnabled();

    fireEvent.click(screen.getByRole("button", { name: "Previous" }));
    expect(screen.getByText("svc-0000")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Previous" })).toBeDisabled();

    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    fireEvent.change(screen.getByPlaceholderText(/Filter catalog/i), {
      target: { value: "worker-1074" },
    });
    expect(screen.getByText("worker-1074")).toBeInTheDocument();
    expect(screen.getByText("1 entries")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Next" })).not.toBeInTheDocument();

    fireEvent.change(screen.getByPlaceholderText(/Filter catalog/i), {
      target: { value: "" },
    });
    expect(screen.getByText("svc-0000")).toBeInTheDocument();
    expect(screen.getByText("Page 1 of 22 · showing 1–50 of 1.1k entries")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(screen.getByText("svc-0050")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Unlinked 75" }));
    expect(screen.getByText("worker-1000")).toBeInTheDocument();
    expect(screen.getByText("Page 1 of 2 · showing 1–50 of 75 entries")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(screen.getByText("Page 2 of 2 · showing 51–75 of 75 entries")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Next" })).toBeDisabled();
  });

  it("resets snapshot pagination when model.services changes and preserves truncated-snapshot server-paging prompts", () => {
    const initial60 = makeServices(60, "alpha");
    const shrunk10 = makeServices(10, "beta");
    const regrown60 = makeServices(60, "gamma");
    const { rerender, unmount } = render(
      <CatalogPage model={{ ...demoModel, source: "live", services: initial60 }} />,
    );
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(screen.getByText("alpha-0050")).toBeInTheDocument();

    rerender(<CatalogPage model={{ ...demoModel, source: "live", services: shrunk10 }} />);
    expect(screen.getByText("beta-0000")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Next" })).not.toBeInTheDocument();

    rerender(<CatalogPage model={{ ...demoModel, source: "live", services: regrown60 }} />);
    expect(screen.getByText("gamma-0000")).toBeInTheDocument();
    expect(screen.queryByText("gamma-0050")).not.toBeInTheDocument();
    expect(screen.getByText("Page 1 of 2 · showing 1–50 of 60 entries")).toBeInTheDocument();
    unmount();

    const demoClient = createDemoApiClient();
    const truncatedSmall: ConsoleModel = {
      ...demoModel,
      source: "live",
      services: makeServices(3, "small"),
      serviceCatalogSummary: {
        count: 3,
        limit: 50,
        truncated: true,
      },
    };
    const { unmount: unmountSmall } = render(
      <MemoryRouter initialEntries={["/catalog"]}>
        <CatalogPage client={demoClient} model={truncatedSmall} />
        <SearchProbe />
      </MemoryRouter>,
    );
    expect(screen.getByText("3+ entries")).toBeInTheDocument();
    expect(
      screen.getByText("Showing 3 loaded rows (more available via server pagination)"),
    ).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Browse paginated (50 / page)" }));
    expect(screen.getByTestId("catalog-search")).toHaveTextContent("?limit=50");
    unmountSmall();

    const truncatedLarge: ConsoleModel = {
      ...demoModel,
      source: "live",
      services: makeServices(1075, "trunc"),
      serviceCatalogSummary: {
        count: 1075,
        limit: 2000,
        truncated: true,
      },
    };
    render(
      <MemoryRouter initialEntries={["/catalog"]}>
        <CatalogPage client={demoClient} model={truncatedLarge} />
      </MemoryRouter>,
    );
    expect(screen.getByText("1.1k+ entries")).toBeInTheDocument();
    expect(
      screen.getByText(
        "Page 1 of 22 · showing 1–50 of 1.1k entries (more available via server pagination)",
      ),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Previous" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Next" })).toBeEnabled();
    expect(
      screen.getByRole("button", { name: "Browse paginated (50 / page)" }),
    ).toBeInTheDocument();
  });
});
