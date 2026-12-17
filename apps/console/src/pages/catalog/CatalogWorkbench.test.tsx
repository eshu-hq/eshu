// pages/catalog/CatalogWorkbench.test.tsx
import { fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router";
import { describe, expect, it } from "vitest";

import { buildRepositoryOptions } from "./catalogPickerOptions";
import { createDemoApiClient } from "../../api/demoClient";
import { demoRepositories } from "../../api/demoFixtures";
import { demoModel } from "../../console/demoModel";
import { CatalogPage } from "../CatalogPage";

function SearchProbe(): React.JSX.Element {
  const loc = useLocation();
  return <output data-testid="catalog-search-probe">{loc.search}</output>;
}

describe("Catalog 3-tab workbench", () => {
  it("loads Correlations tab with default repository scope, evidence summary, and inspector", async () => {
    const client = createDemoApiClient();
    render(
      <MemoryRouter initialEntries={["/catalog?tab=correlations"]}>
        <CatalogPage client={client} model={demoModel} repositories={demoRepositories} />
      </MemoryRouter>,
    );

    expect(screen.getByRole("tab", { name: "Correlations" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(await screen.findByRole("button", { name: /Checkout Service/i })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Checkout Async Worker/i })).toBeInTheDocument();

    const inspector = screen.getByTestId("catalog-correlation-inspector");
    expect(within(inspector).getByText("component:default/checkout-service")).toBeInTheDocument();
    expect(within(inspector).getAllByText("catalog-info.yaml").length).toBeGreaterThan(0);

    // Select the stale worker row and verify drift diagnostics in inspector
    fireEvent.click(screen.getByRole("button", { name: /Checkout Async Worker/i }));
    expect(within(inspector).getByText("owner_mismatch")).toBeInTheDocument();
    expect(
      within(inspector).getByText(/CODEOWNERS declares @example-org\/checkout-ops/i),
    ).toBeInTheDocument();

    // Filter by Go-canonical outcome=unresolved and drift_status=matches
    fireEvent.change(screen.getByLabelText("Correlation outcome"), {
      target: { value: "unresolved" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Apply filters" }));
    expect(
      await screen.findByRole("button", { name: /Checkout Billing Cron/i }),
    ).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Checkout Service/i })).not.toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("Correlation outcome"), {
      target: { value: "" },
    });
    fireEvent.change(screen.getByLabelText("Correlation drift status"), {
      target: { value: "matches" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Apply filters" }));
    expect(await screen.findByRole("button", { name: /Checkout Service/i })).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /Checkout Billing Cron/i }),
    ).not.toBeInTheDocument();
  });

  it("shows explicit scope prompt instead of firing 400 when user clears all scope fields", async () => {
    const client = createDemoApiClient();
    render(
      <MemoryRouter initialEntries={["/catalog?tab=correlations"]}>
        <CatalogPage client={client} model={demoModel} repositories={demoRepositories} />
      </MemoryRouter>,
    );

    expect(await screen.findByRole("button", { name: /Checkout Service/i })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Clear Repository" }));
    fireEvent.click(screen.getByRole("button", { name: "Apply filters" }));

    expect(screen.getByText("Scope selector required")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("lets users search Correlations by human repository name, resolves to canonical repository_id, and keeps Advanced filters open while clearing draft fields", async () => {
    const client = createDemoApiClient();
    const { unmount } = render(
      <MemoryRouter initialEntries={["/catalog?tab=correlations"]}>
        <CatalogPage client={client} model={demoModel} repositories={demoRepositories} />
        <SearchProbe />
      </MemoryRouter>,
    );

    expect(await screen.findByRole("button", { name: /Checkout Service/i })).toBeInTheDocument();
    const repoInput = screen.getByRole("combobox", { name: "Repository" });
    expect(repoInput).toHaveValue(demoRepositories[0]?.name ?? "");

    // Low-level identifiers stay collapsed inside Advanced filters by default.
    const advDetails = screen.getByText("Advanced filters").closest("details");
    expect(advDetails).not.toBeNull();
    expect(advDetails).not.toHaveAttribute("open");

    // Pick another repository by human name -> commits its canonical ID to the URL.
    const secondRepo = demoRepositories[1];
    expect(secondRepo).toBeDefined();
    if (!secondRepo) return;
    fireEvent.focus(repoInput);
    fireEvent.change(repoInput, { target: { value: secondRepo.name } });
    fireEvent.keyDown(repoInput, { key: "Enter" });
    fireEvent.click(screen.getByRole("button", { name: "Apply filters" }));
    expect(screen.getByTestId("catalog-search-probe")).toHaveTextContent(
      `repository_id=${encodeURIComponent(secondRepo.id)}`,
    );
    unmount();

    // Navigating with an advanced URL param opens Advanced filters and clearing
    // the input inside it does not snap the disclosure shut.
    render(
      <MemoryRouter initialEntries={["/catalog?tab=correlations&workload_id=workload:checkout"]}>
        <CatalogPage client={client} model={demoModel} repositories={demoRepositories} />
      </MemoryRouter>,
    );
    const openDetails = screen.getByText("Advanced filters").closest("details");
    expect(openDetails).toHaveAttribute("open");
    const workloadInput = screen.getByLabelText("Correlation workload ID");
    fireEvent.change(workloadInput, { target: { value: "" } });
    expect(openDetails).toHaveAttribute("open");
  });

  it("switches Catalog inventory between Table and Cards views and filters via Bento posture tiles", () => {
    render(
      <MemoryRouter initialEntries={["/catalog"]}>
        <CatalogPage model={demoModel} repositories={demoRepositories} />
      </MemoryRouter>,
    );

    const posture = screen.getByRole("region", { name: "Catalog inventory posture" });
    expect(posture).toBeInTheDocument();

    // Click the "Ownership gaps" Bento tile -> filters to unlinked entries (none in demoModel)
    fireEvent.click(within(posture).getByRole("button", { name: /Ownership gaps/i }));
    expect(screen.getByText("No catalog entries from this source.")).toBeInTheDocument();

    // Click "Indexed entries" Bento tile -> restores all entries
    fireEvent.click(within(posture).getByRole("button", { name: /Indexed entries/i }));
    expect(screen.getByText("checkout-service")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Cards" }));
    expect(screen.getByRole("region", { name: "Catalog cards" })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Table" }));
    expect(screen.getByRole("region", { name: "Catalog entries" })).toBeInTheDocument();
  });

  it("preserves full RepoListItem metadata and repoSlug subtitle when deduplicating repository picker options", () => {
    const opts = buildRepositoryOptions([
      {
        id: "repository:r_1",
        name: "api",
        repoSlug: "payments/api",
        role: "service",
      },
      {
        id: "repository:r_1",
        name: "api",
      },
    ]);
    expect(opts).toHaveLength(1);
    expect(opts[0]?.badge).toBe("service");
    expect(opts[0]?.subtitle).toBe("payments/api");
  });

  it("loads CODEOWNERS tab with bulk summaries and service_catalog vs codeowners precedence", async () => {
    const client = createDemoApiClient();
    const checkoutRepo = demoRepositories.find((r) => r.name === "checkout-service");
    expect(checkoutRepo).toBeDefined();
    if (!checkoutRepo) return;

    render(
      <MemoryRouter initialEntries={["/catalog?tab=codeowners"]}>
        <CatalogPage client={client} model={demoModel} repositories={demoRepositories} />
        <SearchProbe />
      </MemoryRouter>,
    );

    expect(screen.getByRole("tab", { name: "CODEOWNERS" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(await screen.findByRole("button", { name: /checkout-service/i })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /ledger-service/i })).toBeInTheDocument();

    // First repo (checkout-service) auto-opens with service_catalog precedence
    const inspector = screen.getByTestId("catalog-codeowners-inspector");
    expect(await within(inspector).findByText("Service catalog precedence")).toBeInTheDocument();
    expect(within(inspector).getByText("group:default/payments-core")).toBeInTheDocument();
    expect(within(inspector).getByText("/infra/terraform/**")).toBeInTheDocument();

    // Click ledger-service -> inspector switches to CODEOWNERS catch-all fallback precedence
    fireEvent.click(screen.getByRole("button", { name: /ledger-service/i }));
    expect(await within(inspector).findByText("CODEOWNERS fallback")).toBeInTheDocument();
    expect(within(inspector).getByText("/migrations/**")).toBeInTheDocument();

    // Multi-chip Repositories picker resolves human repo search to canonical repository_ids
    const reposPicker = screen.getByRole("combobox", { name: "Repositories" });
    fireEvent.focus(reposPicker);
    fireEvent.change(reposPicker, { target: { value: "checkout" } });
    fireEvent.keyDown(reposPicker, { key: "Enter" });
    expect(screen.getByRole("button", { name: "Remove checkout-service" })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Apply filters" }));
    expect(screen.getByTestId("catalog-search-probe")).toHaveTextContent(
      `repository_ids=${encodeURIComponent(checkoutRepo.id)}`,
    );
  });
});
