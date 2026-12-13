import { render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { describe, expect, it } from "vitest";

import type { EshuApiClient } from "../../api/client";
import type { ConsoleModel } from "../../console/types";
import { VulnDetailPage } from "../VulnDetailPage";

const EMPTY_MODEL: ConsoleModel = {
  source: "live",
  graph: { nodes: [], edges: [] },
  relationships: [],
  series: {
    ingestRate: [],
    queueDepth: [],
    deadLetters: [],
    graphNodes: [],
    graphEdges: [],
    queryP50: [],
    queryP95: [],
    queryP99: [],
    newVulns: [],
    metricsConfigured: true,
  },
  runtime: {
    indexStatus: "healthy",
    repositories: 0,
    workloads: 0,
    platforms: 0,
    instances: 0,
    queueOutstanding: 0,
    inFlight: 0,
    deadLetters: 0,
    succeeded: 0,
    profile: "live",
  },
  services: [],
  languages: [],
  ingesters: [],
  collectorReadiness: [],
  findings: [],
  vulnerabilities: [],
  sbom: null,
  dependencies: [],
  images: [],
  iacResources: [],
  advisories: [],
  advisoryCatalogSummary: { count: 0, limit: 50, truncated: false },
  advisoryCatalogNextCursor: null,
  argoCDApps: [],
  provenance: {
    services: "live",
    languages: "live",
    ingesters: "live",
    findings: "live",
    vulnerabilities: "live",
    sbom: "empty",
    dependencies: "empty",
    images: "empty",
    iacResources: "empty",
    advisories: "empty",
    collectorReadiness: "empty",
  },
  truth: {},
};

const LIVE_TRUTH = {
  capability: "supply_chain.advisory_evidence.list",
  freshness: { state: "fresh" as const },
  level: "exact" as const,
  profile: "production" as const,
};

function renderPage(client: EshuApiClient, initialEntry: string): void {
  render(
    <MemoryRouter initialEntries={[initialEntry]}>
      <Routes>
        <Route
          path="/vulnerabilities/:id"
          element={<VulnDetailPage client={client} model={EMPTY_MODEL} />}
        />
      </Routes>
    </MemoryRouter>,
  );
}

describe("VulnCorrelationTab GHSA resolution", () => {
  it("shows a clean note on Tab 2 when a GHSA-only advisory has no mapped CVE ID", async () => {
    const client = {
      get: async (path: string) => {
        if (path.startsWith("/api/v0/supply-chain/vulnerabilities/GHSA-only-0001")) {
          return {
            data: {
              canonical_id: "GHSA-only-0001",
              cve_ids: [],
              ghsa_ids: ["GHSA-only-0001"],
              sources: [{ source: "ghsa", severity_label: "HIGH", cvss_score: 7.5 }],
              affected_packages: [{ package_id: "pkg:npm/example", fixed_versions: ["1.2.3"] }],
            },
            error: null,
            truth: LIVE_TRUTH,
          };
        }
        return {
          data: { findings: [], count: 0, limit: 25, truncated: false },
          error: null,
          truth: LIVE_TRUTH,
        };
      },
    } as unknown as EshuApiClient;

    renderPage(client, "/vulnerabilities/GHSA-only-0001?tab=correlation");

    await waitFor(() => {
      expect(screen.getByText(/does not have a mapped CVE identifier yet/i)).toBeInTheDocument();
    });
  });

  it("resolves a GHSA advisory's first mapped CVE ID when loading Tab 2 correlation", async () => {
    const correlationPaths: string[] = [];
    const client = {
      get: async (path: string) => {
        if (path.startsWith("/api/v0/supply-chain/vulnerabilities/GHSA-mapped-5555")) {
          return {
            data: {
              canonical_id: "GHSA-mapped-5555",
              cve_ids: ["CVE-2024-5555"],
              ghsa_ids: ["GHSA-mapped-5555"],
              sources: [{ source: "ghsa", severity_label: "HIGH", cvss_score: 7.5 }],
              affected_packages: [{ package_id: "pkg:npm/express", fixed_versions: ["4.21.1"] }],
            },
            error: null,
            truth: LIVE_TRUTH,
          };
        }
        if (path.startsWith("/api/v0/security/cve/")) {
          correlationPaths.push(path);
          return {
            data: {
              cve_id: "CVE-2024-5555",
              code_impact: [],
              security_alerts: [],
              containers_and_sboms: { container_images: [], sbom_attachments: [] },
              cloud_runtime: [],
              blast_radius: [],
              missing_bridges: [],
              summary: {
                code_repos_count: 1,
                alerts_count: 0,
                container_images_count: 0,
                sbom_attachments_count: 0,
                cloud_findings_count: 0,
                cloud_accounts: [],
                toxic_hosts_count: 0,
                correlates_code_and_cloud: false,
              },
            },
            error: null,
            truth: LIVE_TRUTH,
          };
        }
        return { data: null, error: null, truth: null };
      },
    } as unknown as EshuApiClient;

    renderPage(client, "/vulnerabilities/GHSA-mapped-5555?tab=correlation");

    expect(await screen.findByTestId("vuln-correlation-tab")).toBeInTheDocument();
    expect(correlationPaths).toEqual(["/api/v0/security/cve/CVE-2024-5555/correlation"]);
  });
});
