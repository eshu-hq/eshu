// pages/findings/FindingsWorkbench.test.tsx
import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { FindingsCloudSummaryPanel } from "./FindingsCloudSummaryPanel";
import { createDemoApiClient } from "../../api/demoClient";
import { demoModel } from "../../console/demoModel";
import { readyRepositoryCatalog } from "../../repositoryCatalogLifecycle";
import { FindingsPage } from "../FindingsPage";

function FindingsLocationProbe(): React.JSX.Element {
  const loc = useLocation();
  return <output data-testid="findings-location-probe">{loc.search}</output>;
}

describe("FindingsPage 4-tab workbench (demo client)", () => {
  it("loads Cloud Security Findings summary, pivots via bucket click, and opens the inspector", async () => {
    const client = createDemoApiClient();
    render(
      <MemoryRouter initialEntries={["/findings?tab=cloud"]}>
        <FindingsPage client={client} model={demoModel} />
      </MemoryRouter>,
    );

    await screen.findByText("Unprotected port probed on checkout-edge-01");
    expect(screen.getByText("111111111111")).toBeInTheDocument();
    expect(screen.getByText("222222222222")).toBeInTheDocument();

    // Switch summary grouping to source_service and click a bucket to filter.
    fireEvent.click(screen.getByRole("button", { name: "Source service" }));
    const gdBucket = await screen.findByRole("button", { name: "guardduty" });
    fireEvent.click(gdBucket);

    await waitFor(() => {
      expect(
        screen.queryByText("RDS DB instance should prohibit public access"),
      ).not.toBeInTheDocument();
    });
    expect(screen.getByText("Unprotected port probed on checkout-edge-01")).toBeInTheDocument();

    // Inspect the finding row.
    fireEvent.click(screen.getAllByRole("button", { name: "Inspect" })[0]!);
    const inspector = await screen.findByTestId("cloud-finding-inspector");
    expect(inspector).toHaveTextContent("gd-demo-1");
    expect(inspector).toHaveTextContent("198.51.100.42");
    expect(screen.getByRole("link", { name: "Cloud console" })).toHaveAttribute(
      "href",
      "https://console.aws.amazon.com/guardduty/home?region=us-east-1",
    );
  });

  it("loads Code Scanning alerts, filters by severity, and opens the alert inspector", async () => {
    const client = createDemoApiClient();
    render(
      <MemoryRouter initialEntries={["/findings?tab=code"]}>
        <FindingsPage client={client} model={demoModel} />
      </MemoryRouter>,
    );

    await screen.findByText("js/sql-injection");
    expect(screen.getByText("go/ssrf")).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("Code scanning severity"), {
      target: { value: "high" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));

    await waitFor(() => {
      expect(screen.queryByText("js/sql-injection")).not.toBeInTheDocument();
    });
    expect(screen.getByText("go/ssrf")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Inspect" }));
    const inspector = await screen.findByTestId("code-scanning-inspector");
    expect(inspector).toHaveTextContent("internal/webhooks/dispatch.go:L142-L150");
    expect(inspector).toHaveTextContent("CWE-918");
  });

  it("loads Secret Scanning alerts with metadata-only banner, risk badges, and inspector", async () => {
    const client = createDemoApiClient();
    render(
      <MemoryRouter initialEntries={["/findings?tab=secrets"]}>
        <FindingsPage client={client} model={demoModel} />
      </MemoryRouter>,
    );

    await screen.findByText("AWS Access Key ID");
    expect(screen.getByRole("note")).toHaveTextContent("Metadata-only secret scanning");
    expect(screen.getByText("Publicly leaked")).toBeInTheDocument();
    expect(screen.getByText("Push protection bypassed")).toBeInTheDocument();
    expect(screen.getByText("Multi-repo")).toBeInTheDocument();

    fireEvent.click(screen.getAllByRole("button", { name: "Inspect" })[0]!);
    const inspector = await screen.findByTestId("secret-scanning-inspector");
    expect(inspector).toHaveTextContent("aws_access_key_id");
    expect(inspector).toHaveTextContent("scripts/deploy-stage.sh:L19");
  });

  it("clears incompatible Cloud uppercase severity when switching to Code Scanning tab", async () => {
    const client = createDemoApiClient();
    render(
      <MemoryRouter initialEntries={["/findings?tab=cloud&severity=CRITICAL"]}>
        <FindingsPage client={client} model={demoModel} />
      </MemoryRouter>,
    );

    await screen.findByText("Unprotected port probed on checkout-edge-01");
    expect(
      screen.queryByText("RDS DB instance should prohibit public access"),
    ).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("tab", { name: "Code Scanning" }));
    await screen.findByText("js/sql-injection");
    expect(screen.getByText("go/ssrf")).toBeInTheDocument();
    expect(screen.getByLabelText("Code scanning severity")).toHaveValue("");
  });

  it("formats large cloud finding summary KPI counts with compact fmt notation", () => {
    render(
      <FindingsCloudSummaryPanel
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
            count: 0,
            groupBy: "account_id",
            groups: [],
            limit: 50,
            nextOffset: null,
            offset: 0,
            totalFindings: 14280,
            totalGroups: 0,
            totals: {
              crossToolDeduped: 1200,
              exploitAvailable: 2660,
              fixAvailable: 5400,
            },
            truncated: false,
          },
          truth: {
            basis: "authoritative_graph",
            capability: "cloud_findings.summary",
            freshness: { state: "fresh" },
            level: "exact",
            profile: "production",
          },
        }}
      />,
    );

    expect(
      screen.getByRole("region", { name: "Cloud security findings posture" }),
    ).toBeInTheDocument();
    expect(screen.getByText("14.3k")).toBeInTheDocument();
    expect(screen.getByText("2.7k")).toBeInTheDocument();
    expect(screen.getByText("5.4k")).toBeInTheDocument();
    expect(screen.getByText("1.2k")).toBeInTheDocument();
  });

  it("resolves human repository searches to canonical repository_id on Code & Secret Scanning tabs and guards CSS imports", async () => {
    for (const file of [
      "FindingsCloudSummaryPanel.tsx",
      "FindingsCodeScanningTab.tsx",
      "FindingsSecretScanningTab.tsx",
      "../VulnerabilitiesPage.tsx",
      "../ExposurePathPage.tsx",
      "../security/SecurityCommandPage.tsx",
      "../vuln/VulnDetailChrome.tsx",
    ]) {
      const src = readFileSync(resolve(__dirname, file), "utf8");
      expect(src).toMatch(
        /^import\s+["'](?:\.\.\/)+components\/studio\/studioPrimitives\.css["'];/m,
      );
    }

    const client = createDemoApiClient();
    const repositoryCatalog = readyRepositoryCatalog([
      {
        groupKey: "payments",
        groupKind: "product",
        groupReason: "fixture",
        groupSource: "repo_slug_namespace",
        groupTruth: "derived",
        id: "repository:r_checkout",
        isDependency: false,
        name: "checkout-service",
        remoteUrl: "",
        repoSlug: "payments/checkout-service",
      },
    ]);

    render(
      <MemoryRouter initialEntries={["/findings?tab=code"]}>
        <FindingsPage client={client} model={demoModel} repositoryCatalog={repositoryCatalog} />
        <FindingsLocationProbe />
      </MemoryRouter>,
    );

    const codePicker = await screen.findByRole("combobox", { name: "Repository" });
    fireEvent.focus(codePicker);
    fireEvent.change(codePicker, { target: { value: "checkout-service" } });
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));
    expect(screen.getByTestId("findings-location-probe")).toHaveTextContent(
      "repository_id=repository%3Ar_checkout",
    );

    fireEvent.click(screen.getByRole("tab", { name: "Secret Scanning" }));
    const secretPicker = await screen.findByRole("combobox", { name: "Repository" });
    fireEvent.focus(secretPicker);
    fireEvent.change(secretPicker, { target: { value: "checkout-service" } });
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));
    expect(screen.getByTestId("findings-location-probe")).toHaveTextContent(
      "repository_id=repository%3Ar_checkout",
    );
  });
});
