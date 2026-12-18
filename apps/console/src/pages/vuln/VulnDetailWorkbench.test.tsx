import { fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { describe, expect, it } from "vitest";

import { EshuApiHttpError, type EshuApiClient } from "../../api/client";
import type { ConsoleModel } from "../../console/types";
import { VulnDetailPage } from "../VulnDetailPage";

function emptyModel(): ConsoleModel {
  const emptySeries = {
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
  };
  const runtime = {
    indexStatus: "healthy" as const,
    repositories: 0,
    workloads: 0,
    platforms: 0,
    instances: 0,
    queueOutstanding: 0,
    inFlight: 0,
    deadLetters: 0,
    succeeded: 0,
    profile: "live",
  };
  const provenance = {
    services: "live" as const,
    languages: "live" as const,
    ingesters: "live" as const,
    findings: "live" as const,
    vulnerabilities: "live" as const,
    sbom: "empty" as const,
    dependencies: "empty" as const,
    images: "empty" as const,
    iacResources: "empty" as const,
    advisories: "empty" as const,
    collectorReadiness: "empty" as const,
  };
  return {
    source: "live",
    graph: { nodes: [], edges: [] },
    relationships: [],
    series: emptySeries,
    runtime,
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
    provenance,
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
                    service_ids: ["payments-api"],
                    workload_ids: ["workload:payments-api"],
                    package_id: "pkg:npm/react-server-dom",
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
                  service_ids: ["checkout-service"],
                  workload_ids: ["workload:checkout-service"],
                  package_id: "pkg:npm/react-server-dom",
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

    // Inspect row on page 1: plain-English Exposure & Status badges replace raw snake_case tokens
    expect(await screen.findByText(/acme\/checkout-service/i)).toBeInTheDocument();
    expect(screen.getByRole("columnheader", { name: "Exposure" })).toBeInTheDocument();
    expect(screen.getByText("Vulnerable")).toBeInTheDocument();
    expect(screen.getByText("Deployed in runtime")).toBeInTheDocument();
    expect(screen.queryByText("affected_exact")).not.toBeInTheDocument();
    expect(screen.queryByText("deployed_active")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Inspect" }));
    expect(screen.getByTestId("vuln-finding-inspector")).toBeInTheDocument();

    // Advance to page 2 -> first attempt fails with 503 alert + single Retry page button -> retry succeeds
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText(/HTTP 503/i)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Retry page" }));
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

  it("closes an open inspector on filter change, forwards package_id, and supports Previous after a failed page", async () => {
    const findingsPaths: string[] = [];
    const client = {
      get: async (path: string) => {
        if (path.startsWith("/api/v0/supply-chain/vulnerabilities/CVE-2025-7777")) {
          return {
            data: {
              canonical_id: "CVE-2025-7777",
              cve_ids: ["CVE-2025-7777"],
              sources: [{ source: "nvd", severity_label: "HIGH", cvss_score: 8.2 }],
              affected_packages: [
                { package_id: "pkg:npm/alpha", fixed_versions: ["1.1.0"] },
                { package_id: "pkg:npm/beta", fixed_versions: ["2.1.0"] },
              ],
            },
            error: null,
            truth: LIVE_TRUTH,
          };
        }
        if (path.startsWith("/api/v0/supply-chain/impact/findings")) {
          findingsPaths.push(path);
          if (path.includes("after_finding_id=f-p1")) {
            throw new EshuApiHttpError(503);
          }
          if (path.includes("package_id=pkg%3Anpm%2Fbeta")) {
            return {
              data: { findings: [], count: 0, limit: 25, truncated: false },
              error: null,
              truth: LIVE_TRUTH,
            };
          }
          return {
            data: {
              findings: [
                {
                  finding_id: "f-p1",
                  repository_id: "repo-1",
                  repository_name: "acme/checkout-service",
                  service_ids: ["checkout-service"],
                  package_id: "pkg:npm/alpha",
                  package_name: "alpha",
                  observed_version: "1.0.0",
                  impact_status: "affected_exact",
                },
                {
                  finding_id: "f-patched",
                  repository_id: "repo-2",
                  repository_name: "acme/ledger-service",
                  service_ids: ["ledger-service"],
                  package_id: "pkg:npm/alpha",
                  package_name: "alpha",
                  observed_version: "1.1.0",
                  impact_status: "not_affected_known_fixed",
                },
              ],
              count: 2,
              limit: 25,
              truncated: true,
              next_cursor: { after_finding_id: "f-p1" },
            },
            error: null,
            truth: LIVE_TRUTH,
          };
        }
        return { data: null, error: null, truth: null };
      },
    } as unknown as EshuApiClient;

    renderPage(client, "/vulnerabilities/CVE-2025-7777");

    // Switch to All findings, inspect the patched row, then switch back to Vulnerable -> inspector closes
    expect(await screen.findByText(/acme\/checkout-service/i)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /All findings/i }));
    const inspectBtns = screen.getAllByRole("button", { name: "Inspect" });
    fireEvent.click(inspectBtns[1]!);
    expect(screen.getByTestId("vuln-finding-inspector")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /Vulnerable/i }));
    expect(screen.queryByTestId("vuln-finding-inspector")).not.toBeInTheDocument();

    // Advance to page 2 (503), then click Previous -> returns to page 1 cleanly
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText(/HTTP 503/i)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Previous" }));
    expect(await screen.findByText(/acme\/checkout-service/i)).toBeInTheDocument();

    // Filter by pkg:npm/beta (displayed cleanly as "beta") -> sends raw package_id= to Go
    fireEvent.click(screen.getByRole("button", { name: "beta" }));
    expect(
      await screen.findByText(/No vulnerable repository instances match package "beta"/i),
    ).toBeInTheDocument();
    expect(findingsPaths.some((p) => p.includes("package_id=pkg%3Anpm%2Fbeta"))).toBe(true);
    expect(screen.getByText("Security · Advisory Detail")).toBeInTheDocument();
    expect(
      screen.queryByText(/GET \/api\/v0\/supply-chain\/vulnerabilities\/\{id\}/),
    ).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Package: beta/i })).toBeInTheDocument();
  });

  it("translates package_api_call/package_api_unknown into plain-English Exposure badges and hides synthetic workload:repository IDs", async () => {
    const client = {
      get: async (path: string) => {
        if (path.startsWith("/api/v0/supply-chain/vulnerabilities/CVE-2026-25639")) {
          return {
            data: {
              canonical_id: "CVE-2026-25639",
              cve_ids: ["CVE-2026-25639"],
              sources: [{ source: "nvd", severity_label: "HIGH", cvss_score: 7.5 }],
              affected_packages: [
                {
                  package_id: "npm://registry.npmjs.org/axios",
                  ecosystem: "npm",
                  fixed_versions: ["0.30.3", "1.13.5"],
                },
              ],
            },
            error: null,
            truth: LIVE_TRUTH,
          };
        }
        if (path.startsWith("/api/v0/supply-chain/impact/findings")) {
          return {
            data: {
              findings: [
                {
                  finding_id: "f-call",
                  repository_id: "repository:r_1",
                  repository_name: "acme/orders-api",
                  workload_ids: ["workload:repository:r_13ee92f4"],
                  package_id: "npm://registry.npmjs.org/axios",
                  package_name: "axios",
                  observed_version: "0.21.4",
                  impact_status: "affected_exact",
                  priority_bucket: "critical",
                  runtime_reachability: "package_api_call",
                },
                {
                  finding_id: "f-unknown",
                  repository_id: "repository:r_2",
                  repository_name: "acme/billing-api",
                  workload_ids: ["workload:repository:r_bb00046d"],
                  package_id: "npm://registry.npmjs.org/axios",
                  package_name: "axios",
                  observed_version: "1.7.2",
                  impact_status: "affected_exact",
                  priority_bucket: "medium",
                  runtime_reachability: "package_api_unknown",
                },
              ],
              count: 2,
              limit: 25,
              truncated: false,
            },
            error: null,
            truth: LIVE_TRUTH,
          };
        }
        return { data: null, error: null, truth: null };
      },
    } as unknown as EshuApiClient;

    renderPage(client, "/vulnerabilities/CVE-2026-25639");

    expect(await screen.findByText(/acme\/orders-api/i)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "axios" })).toBeInTheDocument();
    const calledBadge = screen.getByText("Called in code");
    const unknownBadge = screen.getByText("Usage unknown");
    expect(calledBadge).toBeInTheDocument();
    expect(calledBadge.className).toContain("crit");
    expect(unknownBadge).toBeInTheDocument();
    expect(unknownBadge.className).toContain("warn");
    expect(screen.queryByText("package_api_call")).not.toBeInTheDocument();
    expect(screen.queryByText("package_api_unknown")).not.toBeInTheDocument();
    expect(screen.queryByText(/workload:repository:r_/)).not.toBeInTheDocument();
  });
});
