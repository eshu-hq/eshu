import { readFileSync } from "node:fs";
import path from "node:path";

import { fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router";
import { vi } from "vitest";

import { CatalogPage } from "./CatalogPage";
import { createDemoApiClient } from "../api/demoClient";
import { demoModel } from "../console/demoModel";
import { emptyConsoleModel } from "../console/liveModel";
import type { ConsoleModel, FindingRow, ServiceRow } from "../console/types";

// liveServices mirrors a live deployment with no correlated catalog manifests:
// no tier/category/domain/language, one owned service, one job known only by
// repository name, and one runtime-backed workload with no repository link.
const liveServices: readonly ServiceRow[] = [
  {
    id: "workload:checkout-api",
    name: "checkout-api",
    kind: "service",
    repo: "checkout-service",
    repoId: "repository:r_checkout/main",
    environments: ["prod", "staging"],
    instanceCount: 3,
    ownershipStatus: "owned",
    truth: "exact",
    freshness: "fresh",
  },
  {
    id: "workload:nightly-export",
    name: "nightly-export",
    kind: "cronjob",
    repo: "export-jobs",
    environments: [],
    ownershipStatus: "owned",
    truth: "exact",
    freshness: "fresh",
  },
  {
    id: "workload:orphan-worker",
    name: "orphan-worker",
    kind: "worker",
    repo: "",
    environments: ["prod"],
    instanceCount: 0,
    ownershipStatus: "unlinked",
    truth: "derived",
    freshness: "fresh",
  },
];
const liveModel: ConsoleModel = { ...demoModel, source: "live", services: liveServices };

describe("CatalogPage", () => {
  it("lists every catalog service from the model", () => {
    render(<CatalogPage model={demoModel} />);

    expect(screen.getByRole("heading", { name: "Catalog" })).toBeInTheDocument();
    expect(screen.getByText(`${demoModel.services.length} entries`)).toBeInTheDocument();
    expect(screen.getByText("checkout-service")).toBeInTheDocument();
    expect(screen.getByText("payments-api")).toBeInTheDocument();
    expect(screen.getByText("ledger-service")).toBeInTheDocument();
    expect(screen.getByText("lib-common")).toBeInTheDocument();
  });

  it("filters rows by the search box and renders the empty state", () => {
    render(<CatalogPage model={demoModel} />);

    fireEvent.change(screen.getByPlaceholderText(/Filter catalog/i), {
      target: { value: "ledger" },
    });

    expect(screen.getByText("ledger-service")).toBeInTheDocument();
    expect(screen.queryByText("checkout-service")).not.toBeInTheDocument();
    expect(screen.queryByText("payments-api")).not.toBeInTheDocument();

    fireEvent.change(screen.getByPlaceholderText(/Filter catalog/i), {
      target: { value: "no-such-entry" },
    });

    expect(screen.getByText("No catalog entries from this source.")).toBeInTheDocument();
  });

  it("invokes onOpenService when a row is clicked", () => {
    const onOpenService = vi.fn();
    render(<CatalogPage model={demoModel} onOpenService={onOpenService} />);

    fireEvent.click(screen.getByText("payments-api"));

    expect(onOpenService).toHaveBeenCalledWith("payments-api");
  });

  it("contains long values in an accessible table scroll region", () => {
    const longName = "customer-account-reconciliation-and-regulatory-reporting-orchestrator";
    const longRepository =
      "platform/customer-account-reconciliation-and-regulatory-reporting-orchestrator";
    const model: ConsoleModel = {
      ...demoModel,
      services: [
        {
          ...demoModel.services[0],
          id: "long-catalog-entry",
          name: longName,
          repo: longRepository,
        },
      ],
    };

    render(<CatalogPage model={model} />);

    const region = screen.getByRole("region", { name: "Catalog entries" });
    expect(region).toHaveAttribute("tabindex", "0");
    expect(region).toHaveClass("catalog-table-scroll");
    expect(region).toContainElement(screen.getByRole("table"));
    expect(screen.getByText(longName)).toHaveAttribute("title", longName);
    expect(screen.getByText(longRepository)).toHaveAttribute("title", longRepository);
  });

  it("renders the Environments column as an env count", () => {
    // The Environments column shows a count ("1 env") rather than the full
    // environment name list so the table stays narrow.
    render(<CatalogPage model={demoModel} />);

    expect(screen.getByRole("columnheader", { name: "Environments" })).toBeInTheDocument();
    expect(screen.getByRole("columnheader", { name: "Repository" })).toBeInTheDocument();
    expect(screen.getByRole("columnheader", { name: "Truth" })).toBeInTheDocument();

    const checkoutRow = screen.getByText("checkout-service").closest("tr");
    expect(checkoutRow).not.toBeNull();
    // checkout-service has 1 environment: shown as "1 env"
    expect(checkoutRow).toHaveTextContent("1 env");

    const libRow = screen.getByText("lib-common").closest("tr");
    expect(libRow).not.toBeNull();
    // lib-common has no environments: shown as em-dash
    expect(libRow).toHaveTextContent("—");
  });

  it("labels the source as demo fixtures vs live", () => {
    const { unmount } = render(<CatalogPage model={demoModel} />);
    expect(screen.getByText("demo fixtures")).toBeInTheDocument();
    unmount();

    const live: ConsoleModel = { ...demoModel, source: "live" };
    render(<CatalogPage model={live} />);
    expect(screen.getByText("live catalog rows")).toBeInTheDocument();
    expect(screen.getByText("GET /api/v0/catalog?limit=2000")).toBeInTheDocument();
  });

  it("shows a loading spinner while the fetch is in flight (loading provenance)", () => {
    // Reproduces issue #3395: during the ~20s GET /api/v0/catalog fetch the page
    // must NOT render 'No catalog entries' — it must show a spinner instead.
    const loading: ConsoleModel = emptyConsoleModel("loading");
    render(<CatalogPage model={loading} />);

    expect(screen.getByRole("status", { name: "Loading catalog" })).toBeInTheDocument();
    expect(screen.queryByText("No catalog entries from this source.")).not.toBeInTheDocument();
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
  });

  it("shows an error state when the catalog section is unavailable", () => {
    const unavailable: ConsoleModel = emptyConsoleModel("unavailable");
    render(<CatalogPage model={unavailable} />);

    expect(screen.queryByRole("status")).not.toBeInTheDocument();
    expect(screen.getByText(/unavailable/i)).toBeInTheDocument();
    expect(screen.queryByText("No catalog entries from this source.")).not.toBeInTheDocument();
  });

  it("renders tier, category, domain, and language columns with demo values", () => {
    render(<CatalogPage model={demoModel} />);

    expect(screen.getByRole("columnheader", { name: "Tier" })).toBeInTheDocument();
    expect(screen.getByRole("columnheader", { name: "Category" })).toBeInTheDocument();
    expect(screen.getByRole("columnheader", { name: "Domain" })).toBeInTheDocument();
    expect(screen.getByRole("columnheader", { name: "Language" })).toBeInTheDocument();

    // checkout-service: tier-1, service, payments, TypeScript
    const checkoutRow = screen.getByText("checkout-service").closest("tr");
    expect(checkoutRow).not.toBeNull();
    expect(checkoutRow).toHaveTextContent("tier-1");
    expect(checkoutRow).toHaveTextContent("payments");
    expect(checkoutRow).toHaveTextContent("TypeScript");

    // lib-common: library tier
    const libRow = screen.getByText("lib-common").closest("tr");
    expect(libRow).not.toBeNull();
    expect(libRow).toHaveTextContent("library");
    expect(libRow).toHaveTextContent("core-engineering");
  });

  it("hides tier/category/domain/language columns when no entry has a value", () => {
    render(<CatalogPage model={liveModel} />);

    for (const name of ["Tier", "Category", "Domain", "Language"]) {
      expect(screen.queryByRole("columnheader", { name })).not.toBeInTheDocument();
    }
    for (const name of ["Name", "Kind", "Repository", "Environments", "Instances", "Truth"]) {
      expect(screen.getByRole("columnheader", { name })).toBeInTheDocument();
    }
    const headerCount = screen.getAllByRole("columnheader").length;
    const row = screen.getByText("checkout-api").closest("tr");
    expect(row?.querySelectorAll("td")).toHaveLength(headerCount);
  });

  it("shows only the manifest columns that at least one entry populates", () => {
    const partial: ConsoleModel = {
      ...liveModel,
      services: [{ ...liveServices[0], tier: "tier-1" }, ...liveServices.slice(1)],
    };
    render(<CatalogPage model={partial} />);

    expect(screen.getByRole("columnheader", { name: "Tier" })).toBeInTheDocument();
    expect(screen.queryByRole("columnheader", { name: "Domain" })).not.toBeInTheDocument();
    const orphanRow = screen.getByText("orphan-worker").closest("tr");
    expect(orphanRow?.querySelectorAll("td")).toHaveLength(
      screen.getAllByRole("columnheader").length,
    );
  });

  it("links the repository to its source page without opening the service", () => {
    const onOpenService = vi.fn();
    render(<CatalogPage model={liveModel} onOpenService={onOpenService} />);

    const link = screen.getByRole("link", { name: "checkout-service" });
    expect(link).toHaveAttribute("href", "/repositories/repository%3Ar_checkout%2Fmain/source");

    link.addEventListener("click", (event) => event.preventDefault());
    fireEvent.click(link);
    expect(onOpenService).not.toHaveBeenCalled();
  });

  it("renders the repository link through the router when one is present", () => {
    render(
      <MemoryRouter>
        <CatalogPage model={liveModel} />
      </MemoryRouter>,
    );

    expect(screen.getByRole("link", { name: "checkout-service" })).toHaveAttribute(
      "href",
      "/repositories/repository%3Ar_checkout%2Fmain/source",
    );
  });

  it("renders repository text without a link when only the name is known", () => {
    render(<CatalogPage model={liveModel} />);

    const row = screen.getByText("nightly-export").closest("tr");
    expect(row).toHaveTextContent("export-jobs");
    expect(screen.queryByRole("link", { name: "export-jobs" })).not.toBeInTheDocument();
  });

  it("flags unlinked workloads with an explicit badge and summary", () => {
    render(<CatalogPage model={liveModel} />);

    const row = screen.getByText("orphan-worker").closest("tr");
    expect(row).toHaveTextContent("Unlinked");
    expect(screen.getByText("3 entries")).toBeInTheDocument();
    expect(screen.getByText("2 owned · 1 unlinked")).toBeInTheDocument();
  });

  it("omits the ownership summary when every entry is owned", () => {
    render(<CatalogPage model={demoModel} />);

    expect(screen.queryByText(/unlinked$/)).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Unlinked 0" })).toBeInTheDocument();
  });

  it("selects unlinked workloads with the Unlinked filter pill", () => {
    render(<CatalogPage model={liveModel} />);

    const pill = screen.getByRole("button", { name: "Unlinked 1" });
    expect(pill).toHaveAttribute("aria-pressed", "false");
    fireEvent.click(pill);

    expect(pill).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByText("orphan-worker")).toBeInTheDocument();
    expect(screen.queryByText("checkout-api")).not.toBeInTheDocument();
    expect(screen.queryByText("nightly-export")).not.toBeInTheDocument();
    expect(screen.getByText("1 entries")).toBeInTheDocument();
  });

  it("filters rows by kind with the Services, Jobs & Workers, and All pills", () => {
    render(<CatalogPage model={liveModel} />);

    fireEvent.click(screen.getByRole("button", { name: "Services 1" }));
    expect(screen.getByText("checkout-api")).toBeInTheDocument();
    expect(screen.queryByText("nightly-export")).not.toBeInTheDocument();
    expect(screen.queryByText("orphan-worker")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Jobs & Workers 2" }));
    expect(screen.queryByText("checkout-api")).not.toBeInTheDocument();
    expect(screen.getByText("nightly-export")).toBeInTheDocument();
    expect(screen.getByText("orphan-worker")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "All 3" }));
    expect(screen.getByText("checkout-api")).toBeInTheDocument();
    expect(screen.getByText("nightly-export")).toBeInTheDocument();
    expect(screen.getByText("orphan-worker")).toBeInTheDocument();
  });

  it("combines the kind pill with the search box", () => {
    render(<CatalogPage model={liveModel} />);

    fireEvent.click(screen.getByRole("button", { name: "Jobs & Workers 2" }));
    fireEvent.change(screen.getByPlaceholderText(/Filter catalog/i), {
      target: { value: "nightly" },
    });

    expect(screen.getByText("nightly-export")).toBeInTheDocument();
    expect(screen.queryByText("orphan-worker")).not.toBeInTheDocument();
  });

  it("shows pluralized environment counts with names on hover and instance counts", () => {
    render(<CatalogPage model={liveModel} />);

    const envs = screen.getByText("2 envs");
    expect(envs).toHaveAttribute("title", "prod, staging");
    expect(screen.getByText("1 env")).toHaveAttribute("title", "prod");

    const cells = (name: string): string[] =>
      [...(screen.getByText(name).closest("tr")?.querySelectorAll("td") ?? [])].map(
        (cell) => cell.textContent ?? "",
      );
    const instances = screen
      .getAllByRole("columnheader")
      .findIndex((header) => header.textContent === "Instances");
    expect(cells("checkout-api")[instances]).toBe("3");
    expect(cells("orphan-worker")[instances]).toBe("0");
    expect(cells("nightly-export")[instances]).toBe("—");
  });

  it("renders the Findings severity bar column header", () => {
    render(<CatalogPage model={demoModel} />);
    expect(screen.getByRole("columnheader", { name: "Findings" })).toBeInTheDocument();
  });

  it("renders a per-row severity bar when findings match the service", () => {
    const findingRow: FindingRow = {
      id: "f1",
      type: "Vulnerability",
      entity: "checkout-service",
      title: "Test finding",
      detail: "detail",
      truth: "derived",
      labels: ["high"],
    };
    const withFindings: ConsoleModel = { ...demoModel, findings: [findingRow] };
    render(<CatalogPage model={withFindings} />);

    // The severity segment has a title attribute with count and severity label
    const segment = screen.getByTitle("1 high");
    expect(segment).toBeInTheDocument();
    expect(segment).toHaveTextContent("1");

    // Other rows with no matching findings show em-dash in the findings cell
    const paymentsRow = screen.getByText("payments-api").closest("tr");
    expect(paymentsRow).not.toBeNull();
  });

  it("filters rows by tier and domain via the search box", () => {
    render(<CatalogPage model={demoModel} />);

    fireEvent.change(screen.getByPlaceholderText(/Filter catalog/i), {
      target: { value: "finance" },
    });

    // Only ledger-service has domain "finance"
    expect(screen.getByText("ledger-service")).toBeInTheDocument();
    expect(screen.queryByText("checkout-service")).not.toBeInTheDocument();
  });

  it("supports 3-tab keyboard navigation in standalone mode without a router", async () => {
    render(<CatalogPage model={demoModel} />);

    const catalogTab = screen.getByRole("tab", { name: "Catalog" });
    const corrTab = screen.getByRole("tab", { name: "Correlations" });
    const codeownersTab = screen.getByRole("tab", { name: "CODEOWNERS" });
    expect(catalogTab).toHaveAttribute("aria-selected", "true");

    fireEvent.keyDown(catalogTab, { key: "ArrowRight" });
    expect(corrTab).toHaveAttribute("aria-selected", "true");
    expect(await screen.findByTestId("catalog-correlations-tab")).toBeInTheDocument();

    fireEvent.keyDown(corrTab, { key: "End" });
    expect(codeownersTab).toHaveAttribute("aria-selected", "true");
    expect(await screen.findByTestId("catalog-codeowners-tab")).toBeInTheDocument();

    fireEvent.keyDown(codeownersTab, { key: "Home" });
    expect(catalogTab).toHaveAttribute("aria-selected", "true");
  });

  it("paginates large loaded snapshots to 50 rows per page and compacts >=1000 counts with fmt()", () => {
    const manyServices: ServiceRow[] = Array.from({ length: 1075 }, (_, i) => {
      const unlinked = i >= 1000;
      const padded = String(i).padStart(4, "0");
      return {
        id: `workload:item-${padded}`,
        name: unlinked ? `worker-${padded}` : `svc-${padded}`,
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
    const largeModel: ConsoleModel = { ...demoModel, source: "live", services: manyServices };

    render(<CatalogPage model={largeModel} />);

    // Title, ownership summary, and filter pills all format >=1000 counts via fmt()
    expect(screen.getByText("1.1k entries")).toBeInTheDocument();
    expect(screen.getByText("1.0k owned · 75 unlinked")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "All 1.1k" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Services 1.0k" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Jobs & Workers 75" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Unlinked 75" })).toBeInTheDocument();

    // Only 50 rows are rendered in the DOM on page 1
    const bodyRows = screen.getByRole("table").querySelectorAll("tbody tr");
    expect(bodyRows).toHaveLength(50);
    expect(screen.getByText("svc-0000")).toBeInTheDocument();
    expect(screen.queryByText("svc-0050")).not.toBeInTheDocument();
    expect(screen.getByText("Page 1 of 22 · showing 1–50 of 1.1k entries")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Previous" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Next" })).toBeEnabled();

    // Advance to page 2 and step back via Previous
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(screen.getByText("svc-0050")).toBeInTheDocument();
    expect(screen.queryByText("svc-0000")).not.toBeInTheDocument();
    expect(screen.getByText("Page 2 of 22 · showing 51–100 of 1.1k entries")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Previous" })).toBeEnabled();

    fireEvent.click(screen.getByRole("button", { name: "Previous" }));
    expect(screen.getByText("svc-0000")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Previous" })).toBeDisabled();

    // Search filters across all 1,075 loaded entries and resets to page 1
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    fireEvent.change(screen.getByPlaceholderText(/Filter catalog/i), {
      target: { value: "worker-1074" },
    });
    expect(screen.getByText("worker-1074")).toBeInTheDocument();
    expect(screen.getByText("1 entries")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Next" })).not.toBeInTheDocument();

    // Clearing search restores page 1
    fireEvent.change(screen.getByPlaceholderText(/Filter catalog/i), {
      target: { value: "" },
    });
    expect(screen.getByText("svc-0000")).toBeInTheDocument();
    expect(screen.getByText("Page 1 of 22 · showing 1–50 of 1.1k entries")).toBeInTheDocument();

    // Switching filter pill from page 2 resets to page 1 of the filtered subset, and Next disables on last page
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
    const makeServices = (count: number, prefix: string): ServiceRow[] =>
      Array.from({ length: count }, (_, i) => {
        const padded = String(i).padStart(4, "0");
        return {
          id: `workload:${prefix}-${padded}`,
          name: `${prefix}-${padded}`,
          kind: "service",
          repo: `repo-${padded}`,
          repoId: `repository:r_${padded}/main`,
          environments: ["prod"],
          instanceCount: 1,
          ownershipStatus: "owned",
          truth: "exact",
          freshness: "fresh",
        };
      });

    // 1. Source change resets page 2 back to page 1 and does not jump back to stale page 2 when regrown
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

    // 2. Truncated snapshot with <=50 rows shows exact loaded count + Browse paginated (50 / page)
    function SearchProbe(): React.JSX.Element {
      const loc = useLocation();
      return <output data-testid="catalog-search">{loc.search}</output>;
    }
    const demoClient = createDemoApiClient();
    const truncatedSmall: ConsoleModel = {
      ...liveModel,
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

    // 3. Truncated snapshot with >=1000 rows shows fmt()+ title, client pager, AND server-paging prompt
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

  it("keeps manifest table min-width compact enough for desktop viewports inside catalogPage.css", () => {
    const css = readFileSync(path.resolve(__dirname, "catalogPage.css"), "utf8");
    const style = document.createElement("style");
    style.textContent = css;
    document.head.appendChild(style);
    try {
      render(<CatalogPage model={demoModel} />);
      const region = screen.getByRole("region", { name: "Catalog entries" });
      const table = screen.getByRole("table");
      expect(getComputedStyle(region).overflowX).toBe("auto");
      expect(getComputedStyle(table).minWidth).toBe("1160px");
      const truthCol = table.querySelector("col.catalog-col-truth");
      const freshnessCol = table.querySelector("col.catalog-col-freshness");
      expect(truthCol).not.toBeNull();
      expect(freshnessCol).not.toBeNull();
      expect(getComputedStyle(truthCol!).width).toBe("90px");
      expect(getComputedStyle(freshnessCol!).width).toBe("94px");
    } finally {
      style.remove();
    }
  });
});
