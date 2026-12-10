import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it } from "vitest";

import { SecurityCommandPage } from "./SecurityCommandPage";
import { EshuApiHttpError, type EshuApiClient } from "../../api/client";
import { createDemoApiClient } from "../../api/demoClient";
import { loadRemediationWorkspace } from "../../api/securityCommand";
import { cachedSecurityLoad, clearSecurityCommandCache } from "../../api/securityCommandCache";
import {
  collapseDelegatedAdminFindings,
  groupRuntimeDeclarations,
  normalizeAndGroupToxicHosts,
  normalizeFindingRow,
} from "../../api/securityCommandNormalize";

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

    // Switch to View 4 (CVE & Dependabot) and verify GitHub Dependabot Alerts sub-tab
    fireEvent.click(screen.getByRole("tab", { name: /4 · CVE, Dependabot & EOL/i }));
    const depTab = await screen.findByRole("tab", { name: /4b · GitHub Dependabot Alerts/i });
    fireEvent.click(depTab);
    expect(await screen.findByText("undici")).toBeTruthy();
    expect(screen.getByText("xlsx")).toBeTruthy();

    // Switch to 4c EOL Runtimes and verify affected repository + file drilldown
    fireEvent.click(screen.getByRole("tab", { name: /4c · EOL Runtimes/i }));
    expect((await screen.findAllByText(/acme\/checkout-service/i)).length).toBeGreaterThan(0);
    expect(await screen.findByText(/iac\/\.terraform-version:1/i)).toBeTruthy();

    // Switch to View 6 (Coverage & Collectors)
    fireEvent.click(screen.getByRole("tab", { name: /6 · Coverage & Collectors/i }));
    expect(await screen.findByText(/Correlation Bridge Coverage/i)).toBeTruthy();
    expect(screen.getByText(/Reducer Domain Backlogs/i)).toBeTruthy();
  });
});
