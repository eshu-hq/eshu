import { fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, vi } from "vitest";

import { demoCatalog, demoEcosystemOverview, demoIndexStatus } from "./api/demoHomeFixtures";
import { App } from "./App";
import { demoModel } from "./console/demoModel";

describe("App demo mode", () => {
  afterEach(() => {
    window.localStorage.clear();
    vi.unstubAllGlobals();
  });

  it("renders demo impact evidence without a live fetch", async () => {
    renderDemoRoute("/impact");

    expect(await screen.findByRole("heading", { level: 2, name: "Impact" })).toBeInTheDocument();
    expect(screen.getByText("Demo fixtures")).toBeInTheDocument();
    expect((await screen.findAllByText("payments-api")).length).toBeGreaterThan(0);
    fireEvent.click(screen.getByRole("tab", { name: "Deployment chain" }));
    expect(
      await screen.findByText(
        "Demo fixture traces checkout-service from repository workflow to image, workload, and cloud resources.",
      ),
    ).toBeInTheDocument();
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  it("renders demo CI/CD correlations without a live fetch", async () => {
    renderDemoRoute("/ci-cd/run-correlations");

    expect(
      await screen.findByRole("heading", { level: 2, name: "CI/CD run correlations" }),
    ).toBeInTheDocument();
    expect(screen.getByText("Demo fixtures")).toBeInTheDocument();
    expect(await screen.findByText("1234")).toBeInTheDocument();
    expect(
      screen.getByText("workflow artifact digest matched deployed checkout image"),
    ).toBeInTheDocument();
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  it("renders demo drift and supply-chain evidence without a live fetch", async () => {
    renderDemoRoute("/cloud-drift");

    expect(
      await screen.findByRole("heading", { level: 2, name: "Cloud Drift" }),
    ).toBeInTheDocument();
    expect(
      await screen.findByText("module.checkout.aws_iam_role.checkout_task"),
    ).toBeInTheDocument();
    expect(screen.getAllByText("observed_without_declaration").length).toBeGreaterThan(0);
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  it("prefills the demo state snapshot on the Terraform drift tab without a live fetch", async () => {
    renderDemoRoute("/cloud-drift?tab=terraform");

    expect(await screen.findByLabelText("State snapshot scope ID")).toHaveValue(
      "state_snapshot:s3:demo-prod",
    );
    expect(await screen.findByText("aws_instance.api")).toBeInTheDocument();
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  it("renders demo SBOM and dependency inventory without a live fetch", async () => {
    renderDemoRoute("/sbom");

    expect(
      await screen.findByRole("heading", { level: 2, name: "SBOM & Attestations" }),
    ).toBeInTheDocument();
    expect(await screen.findByText("3 subjects")).toBeInTheDocument();
    expect(screen.getByText("demo fixtures")).toBeInTheDocument();
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  it("keeps the private API input on the live proxy when switching from demo", async () => {
    renderDemoRoute("/cloud");

    expect(await screen.findByText("aws_lb.frontend")).toBeInTheDocument();
    expect(screen.getByText("Prospect demo")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Demo fixtures" }));

    const dialog = screen.getByRole("dialog", { name: "Data source" });
    const input = screen.getByPlaceholderText("/eshu-api/") as HTMLInputElement;
    expect(input.value).toBe("/eshu-api/");
    expect(within(dialog).queryByText("✓ connected")).not.toBeInTheDocument();
  });

  it("renders demo IaC inventory from the fixture model without unsupported API errors", async () => {
    renderDemoRoute("/iac");

    expect(
      await screen.findByRole("heading", { level: 2, name: "IaC Inventory" }),
    ).toBeInTheDocument();
    expect(screen.getByText("bounded page from the graph")).toBeInTheDocument();
    expect(screen.getByText('module."checkout".aws_iam_role.this')).toBeInTheDocument();
    expect(screen.queryByText(/Failed to load IaC resources/)).not.toBeInTheDocument();
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  it("lazy-loads /findings with client wiring in demo mode without a live fetch", async () => {
    renderDemoRoute("/findings?tab=cloud");

    expect(
      await screen.findByText("Unprotected port probed on checkout-edge-01"),
    ).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Cloud Security Findings" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  // Regression coverage for issue #4746: guided questions run LIVE playbooks
  // against the live query-playbooks API, which is a distinct surface from the
  // demo_fixture provenance path exercised by every test above. Demo mode must
  // keep rendering its existing fixture provenance unchanged (no live fetch,
  // "Prospect demo" banner) on every other route, and the new guided-questions
  // route must explain it needs a live connection rather than silently
  // fabricating a fixture catalog or reaching the network.
  it("keeps the fixture demo_fixture provenance path unchanged and never fetches for guided questions", async () => {
    renderDemoRoute("/guided-questions");

    expect(await screen.findByText(/Guided questions need a live connection/i)).toBeInTheDocument();
    expect(screen.getByText("Prospect demo")).toBeInTheDocument();
    expect(globalThis.fetch).not.toHaveBeenCalled();

    // The demo fixture model itself (backing every other demo route above) is
    // untouched by this surface: every section is still explicitly "demo", not
    // silently promoted to a live-looking provenance.
    expect(Object.values(demoModel.provenance).every((sourceKind) => sourceKind === "demo")).toBe(
      true,
    );
  });

  it("lazy-loads /code-graph?tab=flow with demo code-flow fixtures and zero network fetches", async () => {
    renderDemoRoute("/code-graph?tab=flow");

    expect(await screen.findByTestId("codegraph-flow")).toBeInTheDocument();
    fireEvent.change(screen.getByRole("textbox", { name: "Flow symbol" }), {
      target: { value: "flowFn" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Load flow" }));
    expect(await screen.findByText("flowFn1")).toBeInTheDocument();
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  it("lazy-loads /exposure?tab=compute with demo compute posture fixtures and zero network fetches", async () => {
    renderDemoRoute("/exposure?tab=compute");

    expect(await screen.findByTestId("exposure-compute-tab")).toBeInTheDocument();
    expect(await screen.findByText("i-0a1b2c3d4e5f0001")).toBeInTheDocument();
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  it("lazy-loads /catalog?tab=correlations and ?tab=codeowners in demo mode with zero network fetches", async () => {
    renderDemoRoute("/catalog?tab=correlations");

    expect(await screen.findByTestId("catalog-correlations-tab")).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: /Checkout Service/i })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("tab", { name: "CODEOWNERS" }));
    expect(await screen.findByTestId("catalog-codeowners-tab")).toBeInTheDocument();
    expect(await screen.findByText("Service catalog precedence")).toBeInTheDocument();
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  it("lazy-loads /service-report with demo packet and context fixtures and zero network fetches", async () => {
    renderDemoRoute("/service-report");

    expect(
      await screen.findByText("Demo ECS deployment lane observed in demo-prod"),
    ).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Investigation Packet & Citations" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    fireEvent.click(screen.getByRole("tab", { name: "Runtime Context & Infrastructure" }));
    expect(await screen.findByText("demo-checkout-service-svc")).toBeInTheDocument();
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  it("lazy-loads /dead-code?tab=cross-repo and /dead-code?tab=investigate with demo fixtures and zero network fetches", async () => {
    const first = renderDemoRoute("/dead-code?tab=cross-repo&repo_id=repository:checkout-service");

    expect(await screen.findByTestId("dead-code-cross-repo-tab")).toBeInTheDocument();
    expect(await screen.findByText("legacyDiscount")).toBeInTheDocument();
    expect(globalThis.fetch).not.toHaveBeenCalled();
    first.unmount();

    renderDemoRoute("/dead-code?tab=investigate");
    expect(await screen.findByTestId("dead-code-investigation-tab")).toBeInTheDocument();
    expect(await screen.findByText("reconcileBatchV1")).toBeInTheDocument();
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  it("lazy-loads /replatforming tabs with Go-parity demo fixtures and zero network fetches", async () => {
    renderDemoRoute("/replatforming?scope_kind=account&account_id=123456789012");

    expect(await screen.findByTestId("replatforming-rollups-tab")).toBeInTheDocument();
    expect(
      await screen.findByText(/active AWS replatforming findings matched 123456789012/),
    ).toBeInTheDocument();
    expect(screen.getByTestId("replatforming-page-window")).toHaveTextContent(
      "Findings 1–40 of 40",
    );

    fireEvent.click(screen.getByRole("tab", { name: "Import Plans" }));
    expect(await screen.findByTestId("replatforming-plans-tab")).toBeInTheDocument();
    expect((await screen.findAllByText("security review required")).length).toBeGreaterThan(0);

    fireEvent.click(screen.getByRole("tab", { name: "Ownership Packets" }));
    expect(await screen.findByTestId("replatforming-ownership-tab")).toBeInTheDocument();
    expect(await screen.findByText(/composed 40 ownership packets/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole("tab", { name: "Rogue & IaC Coverage" }));
    expect(await screen.findByTestId("replatforming-posture-tab")).toBeInTheDocument();
    expect((await screen.findAllByText(/demo-prod/i)).length).toBeGreaterThan(0);

    fireEvent.click(screen.getByRole("tab", { name: "Cloud Migration Estimator" }));
    expect(await screen.findByTestId("replatforming-migration-tab")).toBeInTheDocument();
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  it("lazy-loads /service-story with demo story, derive, and context fixtures and zero network fetches", async () => {
    renderDemoRoute("/service-story/checkout-service");

    expect(await screen.findByTestId("service-story-graph-tab")).toBeInTheDocument();
    expect((await screen.findAllByText("consumer-app-01")).length).toBeGreaterThan(0);

    fireEvent.click(screen.getByRole("tab", { name: "Context & Instances" }));
    expect(await screen.findByText("Showing 1–25 of 50")).toBeInTheDocument();
    expect(screen.getByText(/server cap 50 rows per list/)).toBeInTheDocument();
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  it("lazy-loads /repositories?tab=languages with paged demo language buckets and zero network fetches", async () => {
    renderDemoRoute("/repositories?tab=languages");

    expect(await screen.findByTestId("repositories-languages-tab")).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: "typescript" })).toBeInTheDocument();
    expect(screen.getByLabelText("Language inventory pagination")).toBeInTheDocument();
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  it("lazy-loads /explorer matches and context tabs with demo resolve and context fixtures and zero network fetches", async () => {
    renderDemoRoute("/explorer?tab=matches&q=handleRequest");

    expect(await screen.findByTestId("explorer-matches-list")).toBeInTheDocument();
    expect(screen.getByTestId("explorer-matches-total")).toHaveTextContent(
      "Showing 1–10 · at least 11 matches (lower bound)",
    );
    fireEvent.click(screen.getAllByRole("button", { name: "Open context" })[0] as HTMLElement);
    expect(await screen.findByTestId("explorer-context-limits")).toHaveTextContent(
      "Upstream bound",
    );
    fireEvent.change(screen.getByLabelText("Context entity id"), {
      target: { value: "workload:checkout-service" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Load context" }));
    expect(
      await screen.findByText(/Server cap: Go returned the first 50 of 64/),
    ).toBeInTheDocument();
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  it("lazy-loads the repository source browser with a demo tree and zero network fetches", async () => {
    renderDemoRoute("/repositories/repository%3Acheckout-service/source");

    expect(await screen.findByText(/handler_000\.go|internal/)).toBeInTheDocument();
    expect(await screen.findByText(/README\.md/)).toBeInTheDocument();
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  it("lazy-loads /relationships with demo catalog and cursor-paginated edges and zero network fetches", async () => {
    renderDemoRoute("/relationships");

    expect(await screen.findByTestId("relationships-catalog-tab")).toBeInTheDocument();
    expect(await screen.findByText("DEPENDS_ON")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "terraform" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Browse graph →" })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("tab", { name: "Sampled Edges" }));
    expect(await screen.findByTestId("relationships-edges-tab")).toBeInTheDocument();
    expect(await screen.findByText("server/index.ts")).toBeInTheDocument();
    expect(screen.getByTestId("relationships-edges-disclosure")).toHaveTextContent(
      /more edges exist past page 1/i,
    );

    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText(/End of keyset traversal on page 2/)).toBeInTheDocument();
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  it("lazy-loads /topology with demo canvas, network, and dependency tabs and zero network fetches", async () => {
    renderDemoRoute("/topology");

    expect(await screen.findByTestId("topology-canvas-tab")).toBeInTheDocument();
    expect(await screen.findByText("checkout-service.example.test")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("tab", { name: "Network Paths & Entrypoints" }));
    expect(await screen.findByTestId("topology-network-tab")).toBeInTheDocument();
    expect(await screen.findByTestId("topology-network-trunc")).toHaveTextContent(
      /Server cap \(50 rows/,
    );

    fireEvent.click(screen.getByRole("tab", { name: "Upstream & Downstream Dependencies" }));
    expect(await screen.findByTestId("topology-dependencies-tab")).toBeInTheDocument();
    expect(await screen.findByText("platform-gitops")).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "Repository source for platform-gitops" }),
    ).toHaveAttribute("href", "/repositories/repo%3Aplatform-gitops/source");

    fireEvent.click(screen.getByRole("tab", { name: "Derived Lanes" }));
    expect(await screen.findByTestId("topology-derived-tab")).toBeInTheDocument();
    expect(await screen.findByTestId("topology-derived-table")).toBeInTheDocument();
    expect(screen.getByText("Showing 1–25 of 34")).toBeInTheDocument();
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  it("lazy-loads /changed-since across all three workbench tabs with demo fixtures and zero network fetches", async () => {
    renderDemoRoute("/changed-since");

    expect(await screen.findByTestId("changed-since-delta-tab")).toBeInTheDocument();
    expect(await screen.findByText("src/handlers/delta_01.ts")).toBeInTheDocument();
    expect(globalThis.fetch).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("tab", { name: "Packet Comparison" }));
    expect(await screen.findByTestId("changed-since-packet-tab")).toBeInTheDocument();
    expect(await screen.findByText("Evidence packet comparison")).toBeInTheDocument();
    expect(globalThis.fetch).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("tab", { name: "Service Changes" }));
    const serviceInput = await screen.findByLabelText("Service ID");
    fireEvent.change(serviceInput, { target: { value: "checkout-service" } });
    fireEvent.change(screen.getByLabelText("Since generation"), {
      target: { value: "svc-gen-checkout-001" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Load changes" }));
    expect(await screen.findByText("owner:checkout-service:team-commerce")).toBeInTheDocument();
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  it("lazy-loads /nodes with a paged demo inventory and zero network fetches", async () => {
    renderDemoRoute("/nodes?kind=services");

    expect(await screen.findByRole("heading", { name: "Graph entities" })).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: "checkout-service" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Services 120/ })).toBeInTheDocument();
    expect(screen.getByLabelText("Graph entities pagination")).toBeInTheDocument();
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  it("lazy-loads a demo node context with a truncation disclosure and zero network fetches", async () => {
    renderDemoRoute("/nodes?tab=context&entity=workload%3Acheckout-service");

    expect(
      await screen.findByText("Showing 50 of 64 relationships (server cap 50)."),
    ).toBeInTheDocument();
    expect(screen.getByLabelText("Provenance")).toBeInTheDocument();
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  it("keeps Home hero, browse cards, sidebar status card, and Teams panel counts aligned in demo mode (#13291)", async () => {
    renderDemoRoute("/");

    const workloads = demoCatalog.workloads ?? [];
    const expectedRepos = new Set(workloads.map((w) => w.repo_id).filter(Boolean)).size;
    const expectedServices = workloads.length;
    const expectedInstances = workloads.reduce((sum, w) => sum + (w.instance_count ?? 0), 0);

    // Home hero summary matches the shared synthetic demo fixture set (never 128/64/212).
    const heroSummary = `Eshu is connected to ${expectedRepos} repositories, ${expectedServices} services and ${expectedInstances} running instances across your organization.`;
    expect(await screen.findByText(heroSummary)).toBeInTheDocument();
    expect(screen.queryByText(/128 repositories/)).not.toBeInTheDocument();
    expect(screen.queryByText(/64 services/)).not.toBeInTheDocument();
    expect(screen.queryByText(/212 running instances/)).not.toBeInTheDocument();

    // Browse cards match the same counts.
    const browse = screen.getByRole("region", { name: "Browse your organization" });
    expect(
      within(browse).getByRole("link", { name: new RegExp(`Services.*${expectedServices}`) }),
    ).toBeInTheDocument();
    expect(
      within(browse).getByRole("link", { name: new RegExp(`Code.*${expectedRepos}`) }),
    ).toBeInTheDocument();
    expect(
      within(browse).getByRole("link", {
        name: new RegExp(`Infrastructure.*${expectedInstances}`),
      }),
    ).toBeInTheDocument();

    // Sidebar status card matches the same repository count.
    const nav = screen.getByRole("navigation");
    expect(within(nav).getByText(`${expectedRepos} repos`)).toBeInTheDocument();

    // Teams panel service totals match the Home hero and browse Services count.
    const teamsRegion = screen.getByRole("region", { name: "Teams & ownership" });
    await within(teamsRegion).findByText("team-payments");
    const teamCounts = [...teamsRegion.querySelectorAll(".kh-teams li span")].map((node) => {
      const match = /^(\d+)\s+services?/.exec(node.textContent ?? "");
      return match ? Number.parseInt(match[1] ?? "0", 10) : 0;
    });
    expect(teamCounts.reduce((sum, count) => sum + count, 0)).toBe(expectedServices);

    // Underlying demo API fixtures and sidebar runtime model all agree.
    expect(demoEcosystemOverview.repo_count).toBe(expectedRepos);
    expect(demoEcosystemOverview.workload_count).toBe(expectedServices);
    expect(demoEcosystemOverview.instance_count).toBe(expectedInstances);
    expect(demoIndexStatus.repository_count).toBe(expectedRepos);
    expect(demoModel.runtime.repositories).toBe(expectedRepos);
    expect(demoModel.runtime.workloads).toBe(expectedServices);
    expect(demoModel.runtime.instances).toBe(expectedInstances);
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });
});

function renderDemoRoute(path: string): ReturnType<typeof render> {
  window.localStorage.setItem(
    "eshu.console.environment",
    JSON.stringify({ mode: "demo", apiBaseUrl: "", recentApiBaseUrls: [] }),
  );
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => {
      throw new Error("demo must not call network fetch");
    }),
  );
  return render(
    <MemoryRouter initialEntries={[path]}>
      <App />
    </MemoryRouter>,
  );
}
