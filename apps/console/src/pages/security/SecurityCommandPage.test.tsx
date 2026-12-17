import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { describe, expect, it } from "vitest";

import { SecurityCommandPage } from "./SecurityCommandPage";
import { EshuApiHttpError, type EshuApiClient } from "../../api/client";
import { createDemoApiClient } from "../../api/demoClient";
import { EshuEnvelopeError } from "../../api/envelope";
import {
  loadCveCorrelation,
  loadEolRuntimes,
  loadRemediationWorkspace,
  loadSecurityCoverage,
  loadSupplyChainWorkspace,
} from "../../api/securityCommand";
import { cachedSecurityLoad, clearSecurityCommandCache } from "../../api/securityCommandCache";
import {
  collapseDelegatedAdminFindings,
  groupRuntimeDeclarations,
  normalizeAndGroupToxicHosts,
  normalizeFindingRow,
} from "../../api/securityCommandNormalize";
import { emptyConsoleModel } from "../../console/liveModel";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import { FindingsPage } from "../FindingsPage";

describe("SecurityCommandPage", () => {
  it("collapses delegated-admin duplicate findings preferring the copy with affected_resources", () => {
    const adminCopy = normalizeFindingRow({
      uid: "admin-1",
      dedup_key: "gd:key:1",
      source_tool: "guardduty",
      title: "Attack sequence",
      severity: "CRITICAL",
      account_id: "999999999999",
      affected_resources: [],
    });
    const memberCopy = normalizeFindingRow({
      uid: "member-1",
      dedup_key: "gd:key:1",
      source_tool: "guardduty",
      title: "Attack sequence",
      severity: "CRITICAL",
      account_id: "111111111111",
      affected_resources: [{ uid: "aws:ec2:i-01", resource_id: "i-01", name: "app-01" }],
    });
    const res = collapseDelegatedAdminFindings([adminCopy, memberCopy]);
    expect(res.hiddenCount).toBe(1);
    expect(res.findings).toHaveLength(1);
    expect(res.findings[0].uid).toBe("member-1");
    expect(res.findings[0].affected_resources).toHaveLength(1);
    expect(res.findings[0].delegated_admin_duplicates).toBe(1);
  });

  it("groups duplicate toxic-combination rule hits onto 1 row per host", () => {
    const grouped = normalizeAndGroupToxicHosts({
      combinations: [
        {
          host: { uid: "h1", resource_id: "i-001", name: "i-001", account_id: "111111111111" },
          rule_id: "r1",
          rule_title: "Rule One",
          risk_score: 70,
          severity: "HIGH",
          risk_factors: ["public_ip"],
        },
        {
          host: { uid: "h1", resource_id: "i-001", name: "edge-01", account_id: "111111111111" },
          rule_id: "r2",
          rule_title: "Rule Two",
          risk_score: 95,
          severity: "CRITICAL",
          risk_factors: ["active_guardduty"],
        },
      ],
    });
    expect(grouped).toHaveLength(1);
    expect(grouped[0].name).toBe("edge-01");
    expect(grouped[0].hit_count).toBe(2);
    expect(grouped[0].risk_score).toBe(95);
    expect(grouped[0].risk_factors).toEqual(["public_ip", "active_guardduty"]);
  });

  it("separates pinned EOL runtimes from range constraints and preserves affected repo/file locations", () => {
    const grouped = groupRuntimeDeclarations([
      {
        repo_id: "repository:r1",
        repo_name: "acme/service-a",
        relative_path: "iac/.terraform-version",
        line_number: 1,
        runtime: "terraform",
        source_kind: "terraform_version",
        raw_spec: "1.14.6",
        spec_kind: "exact",
        eol_risk: {
          status: "eol",
          cycle: "1.14",
          eol_date: "2026-08-26",
          reason: "terraform 1.14 reached end-of-life on 2026-08-26",
        },
      },
      {
        repo_id: "repository:r2",
        repo_name: "acme/infra-vpc",
        relative_path: "versions.tf",
        line_number: 2,
        runtime: "terraform",
        source_kind: "terraform_required_version",
        raw_spec: ">= 1.0",
        spec_kind: "range",
      },
    ]);

    expect(grouped).toHaveLength(2);
    expect(grouped[0].eol_status).toBe("eol");
    expect(grouped[0].version).toBe("1.14");
    expect(grouped[0].sample_resources).toEqual(["acme/service-a"]);
    expect(grouped[0].declarations[0].relative_path).toBe("iac/.terraform-version");
    expect(grouped[1].eol_status).toBe("unpinned");
    expect(grouped[1].version).toBe(">= 1.0");
    expect(grouped[1].sample_resources).toEqual(["acme/infra-vpc"]);
  });

  it("coalesces concurrent loads and serves cached results until cleared", async () => {
    const client = createDemoApiClient();
    let calls = 0;
    const loader = async (): Promise<number> => {
      calls += 1;
      return calls;
    };
    const [a, b] = await Promise.all([
      cachedSecurityLoad(client, "test:key", loader),
      cachedSecurityLoad(client, "test:key", loader),
    ]);
    expect(a).toBe(1);
    expect(b).toBe(1);
    expect(await cachedSecurityLoad(client, "test:key", loader)).toBe(1);
    clearSecurityCommandCache(client);
    expect(await cachedSecurityLoad(client, "test:key", loader)).toBe(2);
  });

  it("falls back to live findings rollup when extracted eshu-api returns 503 local compute lane", async () => {
    const mockClient = {
      get: async (path: string) => {
        if (path.startsWith("/api/v0/security/remediation/resources")) {
          throw new EshuApiHttpError(503, {
            code: "backend_unavailable",
            message: "eshu-api: local compute lane is not configured",
          });
        }
        if (path.startsWith("/api/v0/security/findings/summary")) {
          return {
            data: { total_findings: 1, groups: [{ key: "111111111111", count: 1 }] },
            truth: null,
            error: null,
          };
        }
        if (path.startsWith("/api/v0/security/findings?")) {
          return {
            data: {
              total: 1,
              findings: [
                {
                  uid: "f1",
                  finding_id: "f1",
                  source_service: "inspector2",
                  title: "CVE-2026-1000",
                  severity_label: "CRITICAL",
                  account_id: "111111111111",
                  affected_resources: [{ uid: "r1", resource_id: "i-123", name: "app-1" }],
                },
              ],
            },
            truth: null,
            error: null,
          };
        }
        return { data: {}, truth: null, error: null };
      },
    } as unknown as EshuApiClient;

    const res = await loadRemediationWorkspace(mockClient);
    expect(res.synthesizedFallback).toBe(true);
    expect(res.resources).toHaveLength(1);
    expect(res.resources[0].resource_id).toBe("i-123");
  });

  it("renders all six tabs in demo mode and navigates Triage -> Blast Radius", async () => {
    const client = createDemoApiClient();
    render(
      <MemoryRouter initialEntries={["/security"]}>
        <SecurityCommandPage client={client} />
      </MemoryRouter>,
    );

    expect(screen.getByText("Security · Command Center")).toBeTruthy();
    expect(screen.getByRole("heading", { name: "Security Command" })).toBeTruthy();
    expect(
      (await screen.findAllByText(/Unprotected port probed on checkout-edge-01/i)).length,
    ).toBeGreaterThan(0);

    // Click Critical KPI card button directly to isolate CRITICAL findings
    fireEvent.click(screen.getByRole("button", { name: /Click to filter Critical/i }));
    await waitFor(() => {
      expect(screen.getByText(/Filtered to Critical/i)).toBeTruthy();
    });
    // Click again to reset
    fireEvent.click(screen.getByRole("button", { name: /Filtered to Critical/i }));

    // Jump directly from Finding drawer to 7-Section Blast Radius
    fireEvent.click(await screen.findByRole("button", { name: /Open 7-Section Blast Radius/i }));
    await waitFor(() => {
      expect(screen.getByRole("heading", { name: /7-Section Host Blast Radius/i })).toBeTruthy();
    });
    expect((await screen.findAllByText(/acme\/checkout-service/i)).length).toBeGreaterThan(0);
    expect((await screen.findAllByText(/@acme\/checkout-team/i)).length).toBeGreaterThan(0);

    // Switch to View 3 (Remediation) and verify zero alert banners
    fireEvent.click(screen.getByRole("tab", { name: /3 · Remediation/i }));
    expect(await screen.findByText(/Summary by Account/i)).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();

    // Switch to View 4 (CVE & Dependabot) and verify 4a (including live correlation stages), 4b, and 4c with zero alert banners
    fireEvent.click(screen.getByRole("tab", { name: /4 · CVE, Dependabot & EOL/i }));
    expect((await screen.findAllByText(/CVE-2025-55182/i)).length).toBeGreaterThan(0);
    expect(await screen.findByText(/Inspector2 finding on checkout-edge-01/i)).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
    const depTab = await screen.findByRole("tab", { name: /4b · GitHub Dependabot Alerts/i });
    fireEvent.click(depTab);
    expect(await screen.findByText("undici")).toBeTruthy();
    expect(screen.getByText("xlsx")).toBeTruthy();

    // Switch to 4c EOL Runtimes and verify affected repository + file drilldown
    fireEvent.click(screen.getByRole("tab", { name: /4c · EOL Runtimes/i }));
    expect((await screen.findAllByText(/acme\/checkout-service/i)).length).toBeGreaterThan(0);
    expect(await screen.findByText(/iac\/\.terraform-version:1/i)).toBeTruthy();

    // Switch to View 5 (Network, Edge & Secrets) and verify 5a, 5b, and 5c with zero alert banners
    fireEvent.click(screen.getByRole("tab", { name: /5 · Network, Edge & Secrets/i }));
    await waitFor(() => {
      expect(screen.queryByText(/Loading AWS security groups/i)).toBeNull();
    });
    expect(screen.queryByRole("alert")).toBeNull();
    fireEvent.click(screen.getByRole("tab", { name: /5b · Cloudflare Edge/i }));
    await waitFor(() => {
      expect(screen.queryByText(/Loading Cloudflare edge/i)).toBeNull();
    });
    expect(screen.queryByRole("alert")).toBeNull();
    fireEvent.click(screen.getByRole("tab", { name: /5c · Hardcoded Secrets/i }));
    expect(await screen.findByText(/aws-access-key/i)).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();

    // Switch to View 6 (Coverage & Collectors)
    fireEvent.click(screen.getByRole("tab", { name: /6 · Coverage & Collectors/i }));
    expect(await screen.findByText(/Correlation Bridge Coverage/i)).toBeTruthy();
    expect(screen.getByText(/Reducer Domain Backlogs/i)).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("supports keyboard Enter selection on master-detail table rows", async () => {
    const client = createDemoApiClient();
    render(
      <MemoryRouter initialEntries={["/security"]}>
        <SecurityCommandPage client={client} />
      </MemoryRouter>,
    );

    await screen.findAllByText(/Unprotected port probed on checkout-edge-01/i);
    const selectableRows = document.querySelectorAll<HTMLTableRowElement>('tr[tabindex="0"]');
    expect(selectableRows.length).toBeGreaterThan(1);
    fireEvent.keyDown(selectableRows[1], { key: "Enter" });
    await waitFor(() => {
      expect(selectableRows[1].getAttribute("aria-selected")).toBe("true");
    });
  });

  it("prevents stale in-flight promise from overwriting fresh cache after clearSecurityCommandCache", async () => {
    const fakeClient = {} as EshuApiClient;
    let resolveSlow!: (v: string) => void;
    let resolveFast!: (v: string) => void;
    const slowPromise = new Promise<string>((r) => {
      resolveSlow = r;
    });
    const fastPromise = new Promise<string>((r) => {
      resolveFast = r;
    });

    const p1 = cachedSecurityLoad(fakeClient, "race-key", () => slowPromise);
    clearSecurityCommandCache(fakeClient);
    const p2 = cachedSecurityLoad(fakeClient, "race-key", () => fastPromise);
    const p2Dedup = cachedSecurityLoad(fakeClient, "race-key", () => Promise.resolve("unexpected"));
    expect(p2Dedup).toBe(p2);

    resolveFast("fresh-value");
    expect(await p2).toBe("fresh-value");

    resolveSlow("stale-value");
    expect(await p1).toBe("stale-value");

    // Subsequent read must still see fresh-value, never stale-value.
    const after = await cachedSecurityLoad(fakeClient, "race-key", () => Promise.resolve("miss"));
    expect(after).toBe("fresh-value");
  });

  it("propagates 500/401/error-envelope failures without caching silent zeros", async () => {
    let calls = 0;
    const failingClient = {
      get: async () => {
        calls += 1;
        throw new EshuApiHttpError(500, { code: "internal_error", message: "internal failure" });
      },
      getJson: async () => {
        calls += 1;
        throw new EshuApiHttpError(500, { code: "internal_error", message: "internal failure" });
      },
      post: async () => {
        calls += 1;
        return {
          data: null,
          truth: null,
          error: { code: "backend_error", message: "runtime query failed" },
        };
      },
    } as unknown as EshuApiClient;

    await expect(loadSupplyChainWorkspace(failingClient)).rejects.toThrow(/internal failure/i);
    await expect(loadSecurityCoverage(failingClient)).rejects.toThrow(/internal failure/i);
    await expect(loadEolRuntimes(failingClient)).rejects.toBeInstanceOf(EshuEnvelopeError);

    // Retry must hit the client again (error was NOT cached).
    const beforeRetry = calls;
    await expect(loadEolRuntimes(failingClient)).rejects.toBeInstanceOf(EshuEnvelopeError);
    expect(calls).toBeGreaterThan(beforeRetry);

    // loadCveCorrelation must also reject HTTP 200 Eshu error envelopes without caching.
    const envelopeErrClient = {
      get: async () => ({
        data: null,
        truth: null,
        error: { code: "graph_unavailable", message: "correlation store down" },
      }),
    } as unknown as EshuApiClient;
    await expect(loadCveCorrelation(envelopeErrClient, "CVE-2025-55182")).rejects.toBeInstanceOf(
      EshuEnvelopeError,
    );
  });

  it("resets useAsyncResource loading state when enabled flips true to false mid-flight", async () => {
    let resolveReq!: (v: string) => void;
    const pending = new Promise<string>((r) => {
      resolveReq = r;
    });

    function Probe({ enabled }: { readonly enabled: boolean }): React.JSX.Element {
      const state = useAsyncResource(() => pending, [], {
        enabled,
        resetDataOnReload: true,
        fallbackError: "err",
      });
      return (
        <output data-testid="probe">{state.loading ? "loading" : (state.data ?? "idle")}</output>
      );
    }

    const { rerender } = render(<Probe enabled={true} />);
    expect(screen.getByTestId("probe").textContent).toBe("loading");

    rerender(<Probe enabled={false} />);
    await waitFor(() => {
      expect(screen.getByTestId("probe").textContent).toBe("idle");
    });

    resolveReq("late");
    await Promise.resolve();
    expect(screen.getByTestId("probe").textContent).toBe("idle");
  });

  it("preserves distinct findings with empty dedup_key and uid without over-collapsing", () => {
    const first = normalizeFindingRow({ title: "Unidentified finding A", severity: "HIGH" });
    const second = normalizeFindingRow({ title: "Unidentified finding B", severity: "CRITICAL" });
    const dupA = normalizeFindingRow({
      uid: "f-1",
      dedup_key: "dup-1",
      title: "Shared finding",
      affected_resources: [],
    });
    const dupB = normalizeFindingRow({
      uid: "f-2",
      dedup_key: "dup-1",
      title: "Shared finding",
      affected_resources: [{ resource_id: "i-123", resource_type: "ec2" }],
    });

    const result = collapseDelegatedAdminFindings([first, second, dupA, dupB]);
    expect(result.hiddenCount).toBe(1);
    expect(result.findings).toHaveLength(3);
    expect(result.findings.map((f) => f.title)).toEqual([
      "Unidentified finding A",
      "Unidentified finding B",
      "Shared finding",
    ]);
    expect(result.findings[0].delegated_admin_duplicates).toBeUndefined();
    expect(result.findings[1].delegated_admin_duplicates).toBeUndefined();
    expect(result.findings[2].delegated_admin_duplicates).toBe(1);
    expect(result.findings[2].affected_resources).toHaveLength(1);
  });

  it("hydrates ?q= into the SecurityEdgeSecretsTab search input when deep-linking /security?tab=edge", async () => {
    const client = createDemoApiClient();
    render(
      <MemoryRouter initialEntries={["/security?tab=edge&q=sg-0abc1234"]}>
        <SecurityCommandPage client={client} />
      </MemoryRouter>,
    );

    const searchInput = await screen.findByLabelText("Filter security groups");
    expect(searchInput).toHaveValue("sg-0abc1234");
  });

  it("surfaces CVE/NVD, CISA KEV, GitHub Dependabot/GHSA, and AppSec sources on Tab 1 and jumps directly to Dependabot", async () => {
    clearSecurityCommandCache();
    const client = {
      get: async (path: string) => {
        if (path.includes("/reconciliations/count")) {
          return {
            data: {
              by_reconciliation_status: { matched: 1980, unmatched: 360 },
              total: 2340,
            },
            error: null,
            truth: null,
          };
        }
        if (path.includes("/reconciliations/inventory")) {
          return {
            data: { buckets: [{ count: 2340, key: "github_dependabot", label: "Dependabot" }] },
            error: null,
            truth: null,
          };
        }
        if (path.includes("/reconciliations?")) {
          return {
            data: {
              reconciliations: [
                {
                  alert_id: "dep-1",
                  package_name: "lodash",
                  provider: "github_dependabot",
                  reconciliation_status: "matched",
                  severity: "HIGH",
                },
              ],
            },
            error: null,
            truth: null,
          };
        }
        if (path.includes("/supply-chain/inventory?group_by=cve_id")) {
          return {
            data: {
              buckets: [
                { count: 14, key: "CVE-2026-1001", severity: "CRITICAL" },
                { count: 6, key: "CVE-2026-1002", severity: "HIGH" },
              ],
            },
            error: null,
            truth: null,
          };
        }
        if (path.includes("kev=true")) {
          return {
            data: {
              findings: [
                { cve_id: "CVE-2026-1001", package_name: "openssl", severity: "CRITICAL" },
              ],
            },
            error: null,
            truth: null,
          };
        }
        if (path.includes("/security/findings/summary")) {
          return {
            data: { by_account: [], by_finding_type: [], by_source_tool: {}, total: 42 },
            error: null,
            truth: null,
          };
        }
        if (path.includes("/security/findings")) {
          return { data: { findings: [] }, error: null, truth: null };
        }
        return { data: {}, error: null, truth: null };
      },
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/security"]}>
        <SecurityCommandPage client={client} />
      </MemoryRouter>,
    );

    const strip = await screen.findByTestId("sec-sources-strip");
    await waitFor(() => {
      expect(strip).toHaveTextContent("42");
      expect(strip).toHaveTextContent("1 CISA KEV");
      expect(strip).toHaveTextContent("Top 100 CVEs · KEV sample");
      expect(strip).toHaveTextContent("2,340");
      expect(strip).toHaveTextContent("1,980 correlated");
    });

    fireEvent.click(screen.getByRole("button", { name: /Open Dependabot alerts/i }));
    await waitFor(() => {
      expect(screen.getByRole("tab", { name: /4b ·.*Dependabot/i })).toHaveAttribute(
        "aria-selected",
        "true",
      );
    });
  });

  it("renders unavailable posture instead of fake zeros when supply-chain or Dependabot reads fail", async () => {
    clearSecurityCommandCache();
    const client = {
      get: async (path: string) => {
        if (path.includes("/supply-chain/")) {
          throw new EshuApiHttpError(503, { code: "unavailable", message: "backend unavailable" });
        }
        if (path.includes("/security/findings/summary")) {
          return {
            data: { by_account: [], by_finding_type: [], by_source_tool: {}, total: 12 },
            error: null,
            truth: null,
          };
        }
        return { data: { findings: [] }, error: null, truth: null };
      },
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/security"]}>
        <SecurityCommandPage client={client} />
      </MemoryRouter>,
    );

    const strip = await screen.findByTestId("sec-sources-strip");
    await waitFor(() => {
      expect(strip).toHaveTextContent("Supply-chain read unavailable");
      expect(strip).toHaveTextContent("Dependabot read unavailable");
    });
    expect(strip).not.toHaveTextContent("0 CISA KEV");
    expect(strip).not.toHaveTextContent("0 correlated");
  });

  it("deep-links /security?tab=supply-chain&view=eol directly to the EOL Runtimes sub-tab", async () => {
    clearSecurityCommandCache();
    const client = createDemoApiClient();
    render(
      <MemoryRouter initialEntries={["/security?tab=supply-chain&view=eol"]}>
        <SecurityCommandPage client={client} />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByRole("tab", { name: /4c ·.*EOL/i })).toHaveAttribute(
        "aria-selected",
        "true",
      );
    });
  });

  it("navigates AppSec posture links directly to Code Scanning and Secret Scanning tabs on FindingsPage", async () => {
    clearSecurityCommandCache();
    const client = createDemoApiClient();
    const model = emptyConsoleModel();

    const first = render(
      <MemoryRouter initialEntries={["/security"]}>
        <Routes>
          <Route path="/security" element={<SecurityCommandPage client={client} />} />
          <Route path="/findings" element={<FindingsPage client={client} model={model} />} />
        </Routes>
      </MemoryRouter>,
    );

    fireEvent.click(await screen.findByRole("link", { name: /Code scanning/i }));
    await waitFor(() => {
      expect(screen.getByRole("tab", { name: "Code Scanning" })).toHaveAttribute(
        "aria-selected",
        "true",
      );
    });
    first.unmount();

    render(
      <MemoryRouter initialEntries={["/security"]}>
        <Routes>
          <Route path="/security" element={<SecurityCommandPage client={client} />} />
          <Route path="/findings" element={<FindingsPage client={client} model={model} />} />
        </Routes>
      </MemoryRouter>,
    );

    fireEvent.click(await screen.findByRole("link", { name: /Secret scanning/i }));
    await waitFor(() => {
      expect(screen.getByRole("tab", { name: "Secret Scanning" })).toHaveAttribute(
        "aria-selected",
        "true",
      );
    });
  });

  it("renders unavailable posture when only the CVE inventory or Dependabot count leg returns 503", async () => {
    clearSecurityCommandCache();
    const client = {
      get: async (path: string) => {
        if (path.includes("group_by=cve_id")) {
          throw new EshuApiHttpError(503, { code: "unavailable", message: "cve leg down" });
        }
        if (path.includes("/reconciliations/count")) {
          throw new EshuApiHttpError(503, { code: "unavailable", message: "count leg down" });
        }
        if (path.includes("kev=true")) {
          return {
            data: { findings: [{ cve_id: "CVE-2026-9001", severity: "CRITICAL" }] },
            error: null,
            truth: null,
          };
        }
        if (path.includes("/security/findings/summary")) {
          return {
            data: { by_account: [], by_finding_type: [], by_source_tool: {}, total: 9 },
            error: null,
            truth: null,
          };
        }
        return {
          data: { buckets: [], findings: [], reconciliations: [] },
          error: null,
          truth: null,
        };
      },
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/security"]}>
        <SecurityCommandPage client={client} />
      </MemoryRouter>,
    );

    const strip = await screen.findByTestId("sec-sources-strip");
    await waitFor(() => {
      expect(strip).toHaveTextContent("CVE inventory unavailable");
      expect(strip).toHaveTextContent("1 CISA KEV");
      expect(strip).toHaveTextContent("Dependabot read unavailable");
    });
    expect(strip).not.toHaveTextContent("0 correlated");
  });
});
