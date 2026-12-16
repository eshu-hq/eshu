import { fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { ExposureComputeSummaryPanel } from "./ExposureComputeSummaryPanel";
import type { EshuApiClient } from "../../api/client";
import { demoExposureResponse } from "../../api/demoExposureFixtures";
import { ExposurePathPage } from "../ExposurePathPage";

function createDemoExposureClient(): EshuApiClient {
  return {
    get: async (rawPath: string) => {
      const [path, query = ""] = rawPath.split("?");
      const res = demoExposureResponse(path ?? "", new URLSearchParams(query));
      if (!res) {
        return {
          data: null,
          error: { code: "not_found", message: `unhandled ${rawPath}` },
          truth: null,
        };
      }
      if (!res.ok) {
        return {
          data: null,
          error: { code: "invalid_argument", message: res.detail },
          truth: null,
        };
      }
      return {
        data: res.data,
        error: null,
        truth: {
          basis: "demo_fixture",
          capability: res.capability,
          freshness: { state: "fresh" },
          level: "exact",
          profile: "demo",
        },
      };
    },
  } as unknown as EshuApiClient;
}

describe("ExposurePathPage multi-tab workbench", () => {
  it("loads Compute Exposure Posture summary + list, filters by bucket click, and opens inspector", async () => {
    const client = createDemoExposureClient();
    render(
      <MemoryRouter initialEntries={["/exposure?tab=compute"]}>
        <ExposurePathPage client={client} />
      </MemoryRouter>,
    );

    expect(await screen.findByTestId("exposure-compute-tab")).toBeInTheDocument();
    expect(await screen.findByText("i-0a1b2c3d4e5f0001")).toBeInTheDocument();
    expect(screen.getByText("Compute resources")).toBeInTheDocument();

    // Click a filterable bucket (PUBLIC_DIRECT) in the summary rollup to narrow the list
    fireEvent.click(screen.getByRole("button", { name: "PUBLIC_DIRECT" }));
    expect(await screen.findByDisplayValue("PUBLIC_DIRECT")).toBeInTheDocument();
    expect(screen.queryByText("billing-reconcile")).not.toBeInTheDocument();

    // Inspect a compute resource with open internet ports and fix breakdown
    fireEvent.click(screen.getByRole("button", { name: /i-0a1b2c3d4e5f0001/ }));
    const inspector = await screen.findByTestId("exposure-compute-inspector");
    expect(within(inspector).getByText("tcp/22")).toBeInTheDocument();
    expect(within(inspector).getByText(/OS update 5/)).toBeInTheDocument();
    expect(within(inspector).getByRole("link", { name: "Open in Graph Explorer" })).toHaveAttribute(
      "href",
      expect.stringContaining("/explorer?q="),
    );
  });

  it("loads Security Groups tab, filters by risk, and opens rule + ENI inspector", async () => {
    const client = createDemoExposureClient();
    render(
      <MemoryRouter initialEntries={["/exposure?tab=security-groups"]}>
        <ExposurePathPage client={client} />
      </MemoryRouter>,
    );

    expect(await screen.findByTestId("exposure-security-groups-tab")).toBeInTheDocument();
    expect(await screen.findByText("prod-checkout-legacy-sg")).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("Security group risk filter"), {
      target: { value: "unused" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Apply filters" }));
    expect(await screen.findByText("staging-orphaned-db-sg")).toBeInTheDocument();
    expect(screen.queryByText("prod-checkout-legacy-sg")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Reset" }));
    expect(await screen.findByText("prod-checkout-legacy-sg")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /prod-checkout-legacy-sg/ }));
    const inspector = await screen.findByTestId("exposure-sg-inspector");
    expect(within(inspector).getByText("eni-01010101")).toBeInTheDocument();
    expect(within(inspector).getByText("5432")).toBeInTheDocument();
  });

  it("loads Cloudflare Edge tab, switches sections, and inspects DNS + WAF ruleset fingerprints", async () => {
    const client = createDemoExposureClient();
    render(
      <MemoryRouter initialEntries={["/exposure?tab=edge"]}>
        <ExposurePathPage client={client} />
      </MemoryRouter>,
    );

    expect(await screen.findByTestId("exposure-edge-tab")).toBeInTheDocument();
    expect(await screen.findByText("checkout.example.test")).toBeInTheDocument();
    expect(screen.getByText("prod-checkout-waf-custom")).toBeInTheDocument();

    // Open DNS inspector
    fireEvent.click(screen.getByRole("button", { name: /checkout\.example\.test/ }));
    const dnsInspector = await screen.findByTestId("exposure-edge-inspector");
    expect(within(dnsInspector).getByText(/outside Cloudflare IP ranges/)).toBeInTheDocument();

    // Switch to WAF rulesets section and inspect expression fingerprints
    fireEvent.click(screen.getByRole("button", { name: "WAF rulesets" }));
    expect(screen.queryByTestId("exposure-edge-dns-panel")).not.toBeInTheDocument();
    fireEvent.click(await screen.findByRole("button", { name: /prod-checkout-waf-custom/ }));
    const wafInspector = await screen.findByTestId("exposure-edge-inspector");
    expect(within(wafInspector).getByText("sha256:fp-checkout-bot-0001")).toBeInTheDocument();
    expect(
      within(wafInspector).getByText(/raw WAF filter expressions are redacted/i),
    ).toBeInTheDocument();
  });

  it("formats large compute exposure KPI counts with compact fmt notation", () => {
    render(
      <ExposureComputeSummaryPanel
        canPrev={false}
        error={null}
        groupBy="account_id"
        loading={false}
        offset={0}
        onChangeGroupBy={vi.fn()}
        onNextOffset={vi.fn()}
        onPrevOffset={vi.fn()}
        onRetry={vi.fn()}
        onSelectBucket={vi.fn()}
        page={{
          data: {
            groupBy: "account_id",
            groups: [],
            limit: 50,
            nextOffset: null,
            offset: 0,
            totals: {
              criticalCount: 1500,
              criticalWithExploitAndFixCount: 1100,
              eolResources: 2300,
              fixAppDep: 1200,
              fixKernelReboot: 1400,
              fixOsUpdate: 1600,
              highCount: 0,
              informationalCount: 0,
              lowCount: 0,
              mediumCount: 0,
              noFixYet: 0,
              publicExploitCount: 0,
              totalFindingsCount: 12400,
              totalResources: 3200,
              withFixAvailable: 4200,
              withPublicExploit: 1800,
            },
            truncated: false,
          },
          truth: {
            basis: "authoritative_graph",
            capability: "exposure.compute",
            freshness: { state: "fresh" },
            level: "exact",
            profile: "production",
          },
        }}
      />,
    );

    expect(screen.getByText("3.2k")).toBeInTheDocument();
    expect(screen.getByText("1.5k")).toBeInTheDocument();
    expect(screen.getByText("2.3k")).toBeInTheDocument();
    expect(screen.getByText("4.2k")).toBeInTheDocument();
    expect(screen.getByText("12.4k total findings")).toBeInTheDocument();
  });
});
