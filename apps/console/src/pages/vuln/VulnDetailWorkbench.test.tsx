import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { describe, expect, it } from "vitest";

import { EshuApiHttpError, type EshuApiClient } from "../../api/client";
import type { ConsoleModel } from "../../console/types";
import { VulnDetailPage } from "../VulnDetailPage";

function emptyModel(): ConsoleModel {
  return {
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
}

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
          element={<VulnDetailPage client={client} model={emptyModel()} />}
        />
      </Routes>
    </MemoryRouter>,
  );
}

describe("VulnDetailPage 3-tab workbench", () => {
  it("renders KEV/withdrawn/truncation banners, paged findings with inspector, and keyboard-navigable tabs", async () => {
    let page2Attempt = 0;
    const client = {
      get: async (path: string) => {
        if (path.startsWith("/api/v0/supply-chain/vulnerabilities/CVE-2025-55182")) {
          return {
            data: {
              canonical_id: "CVE-2025-55182",
              cve_ids: ["CVE-2025-55182"],
              ghsa_ids: ["GHSA-demo-55182"],
              osv_ids: ["OSV-2025-55182"],
              sources: [
                {
                  source: "nvd",
                  advisory_id: "CVE-2025-55182",
                  published_at: "2025-12-03T18:00:00Z",
                  withdrawn_at: "2025-12-20T00:00:00Z",
                  severity_label: "CRITICAL",
                  cvss_score: 9.8,
                  cvss_vector: "CVSS:3.1/AV:N",
                  cwes: ["CWE-502"],
                },
              ],
              source_disagreements: [
                {
                  field: "cvss_score",
                  values: [
                    { source: "nvd", value: "9.8" },
                    { source: "ghsa", value: "10.0" },
                  ],
                },
              ],
              affected_packages: [
                {
                  package_id: "pkg:npm/react-server-dom",
                  ecosystem: "npm",
                  affected_range: ">= 19.0.0, < 19.0.1",
                  fixed_versions: ["19.0.1"],
                },
              ],
              affected_products: [
                {
                  source: "nvd",
                  criteria: "cpe:2.3:a:meta:react_server_dom:*:*:*:*:*:node.js:*:*",
                  vulnerable: true,
                  version_start_including: "19.0.0",
                  version_end_excluding: "19.0.1",
                },
              ],
              epss: [{ probability: "0.942", percentile: "0.998", score_date: "2026-01-14" }],
              kev: [
                {
                  source: "cisa_kev",
                  date_added: "2025-12-05",
                  due_date: "2025-12-26",
                  required_action: "Upgrade immediately",
                  known_ransomware_campaign_use: "Known",
                },
              ],
              evidence_fact_ids: ["fact:adv:1"],
              latest_observed_at: "2026-01-15T12:00:00Z",
              source_freshness: "active",
              source_confidence: "high",
              truncated: true,
              affected_product_count: 64,
              affected_products_truncated: true,
            },
            error: null,
            truth: LIVE_TRUTH,
          };
        }
        if (path.startsWith("/api/v0/supply-chain/impact/findings")) {
          if (path.includes("after_finding_id=f-1")) {
            page2Attempt += 1;
            if (page2Attempt === 1) {
              throw new EshuApiHttpError(503);
            }
            return {
              data: {
                findings: [
                  {
                    finding_id: "f-2",
                    repository_id: "repo-2",
                    repository_name: "acme/payments-api",
                    package_name: "react-server-dom",
                    observed_version: "19.0.0",
                    impact_status: "affected_exact",
                    priority_bucket: "P0",
                    runtime_reachability: "deployed_active",
                  },
                ],
                count: 1,
                limit: 25,
                truncated: false,
              },
              error: null,
              truth: LIVE_TRUTH,
            };
          }
          return {
            data: {
              findings: [
                {
                  finding_id: "f-1",
                  repository_id: "repo-1",
                  repository_name: "acme/checkout-service",
                  package_name: "react-server-dom",
                  observed_version: "19.0.0",
                  impact_status: "affected_exact",
                  priority_bucket: "P0",
                  runtime_reachability: "deployed_active",
                },
              ],
              count: 1,
              limit: 25,
              truncated: true,
              next_cursor: { after_finding_id: "f-1" },
            },
            error: null,
            truth: LIVE_TRUTH,
          };
        }
        if (path.startsWith("/api/v0/security/cve/CVE-2025-55182/correlation")) {
          return {
            data: {
              cve_id: "CVE-2025-55182",
              code_impact: [],
              security_alerts: [],
              containers_and_sboms: { container_images: [], sbom_attachments: [] },
              cloud_runtime: [],
              blast_radius: [],
              missing_bridges: [
                { stage: "cloud_runtime", code: "no_cloud_findings", detail: "No cloud findings" },
              ],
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

    renderPage(client, "/vulnerabilities/CVE-2025-55182");

    expect(await screen.findByText(/CISA Known Exploited Vulnerability/i)).toBeInTheDocument();
    expect(screen.getByText(/Withdrawn advisory notice/i)).toBeInTheDocument();
    expect(screen.getByText(/Bounded response truncation/i)).toBeInTheDocument();
    expect(screen.getByText(/OSV-2025-55182/)).toBeInTheDocument();

    // Inspect row on page 1
    expect(await screen.findByText(/acme\/checkout-service/i)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Inspect" }));
    expect(screen.getByTestId("vuln-finding-inspector")).toBeInTheDocument();

    // Advance to page 2 -> first attempt fails with 503 alert + Retry page -> retry succeeds
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText(/HTTP 503/i)).toBeInTheDocument();
    fireEvent.click(screen.getAllByRole("button", { name: "Retry page" })[0]!);
    expect(await screen.findByText(/acme\/payments-api/i)).toBeInTheDocument();

    // Keyboard tab navigation to Tab 2 (6-stage correlation) and Tab 3 (Source & CPE evidence)
    const overviewTab = screen.getByRole("tab", { name: "Overview & impact" });
    fireEvent.keyDown(overviewTab, { key: "ArrowRight" });
    expect(await screen.findByTestId("vuln-correlation-tab")).toBeInTheDocument();
    expect(screen.getByText("no_cloud_findings")).toBeInTheDocument();

    const corrTab = screen.getByRole("tab", { name: "6-stage correlation" });
    fireEvent.keyDown(corrTab, { key: "ArrowRight" });
    expect(await screen.findByTestId("vuln-evidence-tab")).toBeInTheDocument();
    expect(screen.getByText(/cpe:2.3:a:meta:react_server_dom/i)).toBeInTheDocument();
    expect(screen.getByText("fact:adv:1")).toBeInTheDocument();
  });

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
});
