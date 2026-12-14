import { act, render } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { vi } from "vitest";

import { EshuApiClient } from "./api/client";
import { APP_ROUTE_PATHS } from "./appRoutePaths";
import { AppRoutes } from "./appRoutes";
import { demoModel } from "./console/demoModel";
import { loadingRepositoryCatalog } from "./repositoryCatalogLifecycle";

// What each route shows while every request is still pending. The per-page e2e
// gate cannot tell a spinner from a page, so a route must either carry
// data-page-loading or still show its own heading. A new route needs a row, and
// a page that turns into a bare placeholder fails here.
//
// Not caught: an unmarked loading panel under a page's own heading.
type PendingState = "marker" | { readonly heading: string };

const pendingStates: Record<keyof typeof APP_ROUTE_PATHS, PendingState> = {
  root: { heading: "What do you want to know?" },
  status: "marker",
  dashboard: { heading: "Code-to-cloud topology" },
  ask: { heading: "Ask Eshu" },
  semanticSearch: { heading: "Semantic Search" },
  contentSearch: { heading: "File content search" },
  guidedQuestions: { heading: "Guided Questions" },
  impact: { heading: "Impact" },
  exposure: { heading: "Exposure Path" },
  changedSince: { heading: "Changed Since" },
  explorer: { heading: "Graph Explorer" },
  relationships: { heading: "Relationships" },
  serviceStory: { heading: "Service evidence graph" },
  serviceStoryDetail: { heading: "Service evidence graph" },
  serviceReport: { heading: "Service intelligence report" },
  serviceReportDetail: { heading: "Service intelligence report" },
  nodes: { heading: "Nodes" },
  codeGraph: { heading: "Code graph" },
  repositories: { heading: "Repositories" },
  repositorySource: { heading: "ledger-service · source" },
  cloud: { heading: "Cloud" },
  ciCdRunCorrelations: { heading: "CI/CD run correlations" },
  cloudDrift: { heading: "Cloud Drift" },
  secretsIam: { heading: "Secrets/IAM posture" },
  topology: { heading: "Topology" },
  incidents: { heading: "Incident context" },
  incidentContext: { heading: "Incident context" },
  catalog: { heading: "Catalog" },
  images: { heading: "Container Images" },
  capabilities: { heading: "Capability Matrix" },
  surfaceInventory: { heading: "Surface Inventory" },
  iac: { heading: "IaC Inventory" },
  replatforming: { heading: "Replatforming & Cloud Portability" },
  security: { heading: "Security Command" },
  findings: { heading: "Findings" },
  deadCode: { heading: "Dead code" },
  vulnerabilities: { heading: "Vulnerabilities" },
  vulnerabilityDetail: { heading: "ledger-service" },
  sbom: { heading: "SBOM & Attestations" },
  dependencies: { heading: "Dependencies" },
  observability: { heading: "Observability" },
  collectorReadiness: { heading: "Collector Readiness" },
  operations: { heading: "Operations" },
  freshnessCausality: { heading: "Freshness Causality" },
  profile: "marker",
  admin: { heading: "Admin" },
  workspace: "marker",
};

function concretePath(path: string): string {
  return path
    .replace(":serviceName", "checkout-api")
    .replace(":entityKind", "services")
    .replace(":entityId", "checkout-api")
    .replace(":incidentId", "inc-1")
    .replace(":id", "ledger-service");
}

const pendingFetch = (): Promise<Response> => new Promise<Response>(() => undefined);

// renderPending mounts one route in a connected shell and waits for its code
// chunk, so the assertion sees the page's own state, not the Suspense fallback.
async function renderPending(path: string): Promise<HTMLElement> {
  vi.stubGlobal("fetch", vi.fn(pendingFetch));
  window.localStorage.setItem(
    "eshu.console.environment",
    JSON.stringify({ mode: "private", apiBaseUrl: "/eshu-api/", recentApiBaseUrls: [] }),
  );
  const client = new EshuApiClient({ baseUrl: "/eshu-api/", fetcher: pendingFetch });
  const { container } = render(
    <MemoryRouter initialEntries={[concretePath(path)]}>
      <AppRoutes
        model={demoModel}
        client={client}
        source={{ base: "/eshu-api/", key: "", mode: "private", status: "connected", msg: "" }}
        repositories={[]}
        repositoryCatalog={loadingRepositoryCatalog}
        onOpenService={() => undefined}
      />
    </MemoryRouter>,
  );
  await act(async () => {
    await vi.dynamicImportSettled();
  });
  return container;
}

describe("route pending state", () => {
  afterEach(() => {
    window.localStorage.clear();
  });

  it("has a row for every production route", () => {
    expect(Object.keys(pendingStates).sort()).toEqual(Object.keys(APP_ROUTE_PATHS).sort());
  });

  it.each(Object.entries(APP_ROUTE_PATHS) as [keyof typeof APP_ROUTE_PATHS, string][])(
    "%s (%s) is marked as loading or shows its own heading",
    async (key, path) => {
      const container = await renderPending(path);
      const expected = pendingStates[key];

      if (expected === "marker") {
        expect(container.querySelector("[data-page-loading]")).not.toBeNull();
        return;
      }
      const headings = Array.from(container.querySelectorAll("h1, h2, h3"), (node) =>
        node.textContent?.trim(),
      );
      expect(headings).toContain(expected.heading);
    },
  );
});
