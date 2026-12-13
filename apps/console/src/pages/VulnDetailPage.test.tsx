import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { Link, MemoryRouter, Route, Routes } from "react-router";

import { VulnDetailPage } from "./VulnDetailPage";
import { EshuApiHttpError, type EshuApiClient } from "../api/client";
import type { ConsoleModel } from "../console/types";

function modelWithVulnerability(): ConsoleModel {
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
    vulnerabilities: [
      {
        id: "CVE-2025-13465",
        package: "serialize-javascript",
        severity: "high",
        cvss: 8.1,
        kev: false,
        fixedVersion: "7.0.3",
        services: ["checkout-api"],
      },
    ],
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

describe("VulnDetailPage", () => {
  it("shows an unavailable state when the advisory and impact rows are empty", async () => {
    const client = {
      get: async () => ({ data: null, truth: null, error: null }),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/vulnerabilities/CVE-2025-00000"]}>
        <Routes>
          <Route
            element={<VulnDetailPage client={client} model={modelWithVulnerability()} />}
            path="/vulnerabilities/:id"
          />
        </Routes>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByRole("heading", { name: "Advisory unavailable" })).toBeInTheDocument();
    });
    expect(screen.queryByText("Severity")).not.toBeInTheDocument();
  });

  it("falls back to source-backed impact facts when extended advisory evidence is empty", async () => {
    const client = {
      get: async () => ({ data: null, truth: null, error: null }),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/vulnerabilities/CVE-2025-13465"]}>
        <Routes>
          <Route
            element={<VulnDetailPage client={client} model={modelWithVulnerability()} />}
            path="/vulnerabilities/:id"
          />
        </Routes>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByText("Severity")).toBeInTheDocument();
    });
    expect(screen.getByText("high")).toBeInTheDocument();
    expect(screen.getByText("serialize-javascript")).toBeInTheDocument();
    expect(screen.getByText(/Showing reachable impact facts from/)).toBeInTheDocument();
    expect(screen.getByText("GET /api/v0/supply-chain/impact/findings")).toBeInTheDocument();
  });

  it("loads the supply-chain impact investigation packet for the selected advisory", async () => {
    const calls: string[] = [];
    const client = {
      get: async (path: string) => {
        calls.push(path);
        if (path.startsWith("/api/v0/supply-chain/vulnerabilities/")) {
          return { data: null, truth: null, error: null };
        }
        if (path.startsWith("/api/v0/investigations/supply-chain/impact/packet")) {
          return {
            data: {
              answer: {
                summary: "Advisory impact packet is supported.",
                supported: true,
                truth_class: "exact",
              },
              bounds: { max_source_facts: 200, truncated: false },
              graph_answers: [{ id: "graph:supply:1", present: true, relation: "AFFECTED_BY" }],
              identity: { family: "supply_chain_impact", scope: { cve_id: "CVE-2025-13465" } },
              missing_evidence: [],
              packet_id: "investigation-evidence-packet:supply-demo",
              reducer_decisions: [{ id: "decision:supply:1", state: "admitted" }],
              redaction: { profile: "share_safe_v2" },
              reproduce: [
                { kind: "http", route: "/api/v0/investigations/supply-chain/impact/packet" },
              ],
              schema: "investigation_evidence_packet.v2",
              source_facts: [{ evidence_family: "supply_chain", fact_id: "fact:supply:1" }],
              validation: { valid: true },
            },
            error: null,
            truth: {
              capability: "supply_chain.impact_explanation.read",
              freshness: { state: "fresh" },
              level: "exact",
              profile: "production",
            },
          };
        }
        throw new Error(`unexpected path ${path}`);
      },
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/vulnerabilities/CVE-2025-13465"]}>
        <Routes>
          <Route
            element={<VulnDetailPage client={client} model={modelWithVulnerability()} />}
            path="/vulnerabilities/:id"
          />
        </Routes>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByText("investigation-evidence-packet:supply-demo")).toBeInTheDocument();
    });
    expect(screen.getByText("fact:supply:1")).toBeInTheDocument();
    expect(calls).toContain(
      "/api/v0/investigations/supply-chain/impact/packet?cve_id=CVE-2025-13465&package_id=serialize-javascript&max_source_facts=50",
    );
  });

  it("resets package filter across advisory route transitions and shows accurate filtered empty copy", async () => {
    const client = {
      get: async (path: string) => {
        if (path.includes("/supply-chain/vulnerabilities/CVE-2025-1111")) {
          return {
            data: {
              canonical_id: "CVE-2025-1111",
              sources: [{ severity_label: "high", cvss_score: 7.5 }],
              affected_packages: [
                { package: "pkg-a", fixed_versions: ["1.0.1"] },
                { package: "pkg-b", fixed_versions: ["2.0.1"] },
              ],
            },
            error: null,
            truth: null,
          };
        }
        if (path.includes("/supply-chain/vulnerabilities/CVE-2025-2222")) {
          return {
            data: {
              canonical_id: "CVE-2025-2222",
              sources: [{ severity_label: "high", cvss_score: 8.0 }],
              affected_packages: [{ package: "pkg-c", fixed_versions: ["3.0.1"] }],
            },
            error: null,
            truth: null,
          };
        }
        if (path.includes("cve_id=CVE-2025-1111")) {
          return {
            data: {
              findings: [
                {
                  finding_id: "f-1",
                  repository_id: "repo-1",
                  repository_name: "acme/repo-one",
                  package_name: "pkg-a",
                  observed_version: "1.0.0",
                  impact_status: "vulnerable",
                },
              ],
            },
            error: null,
            truth: null,
          };
        }
        if (path.includes("cve_id=CVE-2025-2222")) {
          return {
            data: {
              findings: [
                {
                  finding_id: "f-2",
                  repository_id: "repo-2",
                  repository_name: "acme/repo-two",
                  package_name: "pkg-c",
                  observed_version: "3.0.0",
                  impact_status: "vulnerable",
                },
              ],
            },
            error: null,
            truth: null,
          };
        }
        return { data: null, error: null, truth: null };
      },
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/vulnerabilities/CVE-2025-1111"]}>
        <Routes>
          <Route
            path="/vulnerabilities/:id"
            element={
              <>
                <Link to="/vulnerabilities/CVE-2025-2222">Next advisory</Link>
                <VulnDetailPage client={client} model={modelWithVulnerability()} />
              </>
            }
          />
        </Routes>
      </MemoryRouter>,
    );

    expect(await screen.findByText(/acme\/repo-one/i)).toBeInTheDocument();
    // Filter to pkg-b (which has 0 findings) -> must NOT falsely claim all repos are already patched.
    fireEvent.click(screen.getByRole("button", { name: "pkg-b" }));
    expect(
      await screen.findByText(/No vulnerable repository instances match package "pkg-b"/i),
    ).toBeInTheDocument();

    // Navigate to CVE-2025-2222 -> pkgFilter must reset so acme/repo-two is visible.
    fireEvent.click(screen.getByRole("link", { name: "Next advisory" }));
    expect(await screen.findByText(/acme\/repo-two/i)).toBeInTheDocument();
  });

  it("distinguishes backend 503 errors on advisory detail and allows retrying in place", async () => {
    let attempts = 0;
    const client = {
      get: async (path: string) => {
        if (path.startsWith("/api/v0/supply-chain/vulnerabilities/CVE-2025-9999")) {
          attempts += 1;
          if (attempts === 1) {
            throw new EshuApiHttpError(503, {
              code: "backend_unavailable",
              message: "advisory reader restarting",
            });
          }
          return {
            data: {
              canonical_id: "CVE-2025-9999",
              cve_ids: ["CVE-2025-9999"],
              sources: [{ source: "nvd", severity_label: "HIGH", cvss_score: 8.4 }],
              affected_packages: [{ package_id: "pkg:npm/demo", fixed_versions: ["2.0.0"] }],
            },
            error: null,
            truth: {
              capability: "supply_chain.advisory_evidence.list",
              freshness: { state: "fresh" as const },
              level: "exact" as const,
              profile: "production" as const,
            },
          };
        }
        return {
          data: { findings: [], count: 0, limit: 25, truncated: false },
          error: null,
          truth: null,
        };
      },
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/vulnerabilities/CVE-2025-9999"]}>
        <Routes>
          <Route
            element={<VulnDetailPage client={client} model={modelWithVulnerability()} />}
            path="/vulnerabilities/:id"
          />
        </Routes>
      </MemoryRouter>,
    );

    expect(
      await screen.findByRole("heading", { name: "Advisory unavailable" }),
    ).toBeInTheDocument();
    expect(screen.getByText(/HTTP 503: advisory reader restarting/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("8.4")).toBeInTheDocument();
    expect(screen.getByRole("tablist", { name: "Vulnerability detail views" })).toBeInTheDocument();
  });
});
