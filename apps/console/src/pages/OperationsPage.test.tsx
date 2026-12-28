import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { OperationsPage } from "./OperationsPage";
import { demoModel } from "../console/demoModel";
import { emptySeries } from "../console/liveModel";

describe("OperationsPage", () => {
  it("labels repository language inventory with the aggregate endpoint", () => {
    render(<OperationsPage model={demoModel} />);

    expect(screen.getByText("Operations · Runtime & Pipeline")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Operations runtime summary" })).toBeInTheDocument();
    expect(screen.getByText("GET /api/v0/repositories/language-inventory")).toBeInTheDocument();
    expect(screen.queryByText("GET /api/v0/repositories/by-language")).not.toBeInTheDocument();
  });

  it("renders live query latency series when metrics samples are available", () => {
    render(
      <OperationsPage
        model={{
          ...demoModel,
          series: {
            ...demoModel.series,
            deadLetters: [0, 1],
            queryP50: [3],
            queryP95: [7],
            queryP99: [11],
          },
        }}
      />,
    );

    expect(screen.getByText("Query latency")).toBeInTheDocument();
    expect(screen.getByText("p50 3ms · p95 7ms · p99 11ms")).toBeInTheDocument();
    const runtimeStrip = screen.getByRole("region", { name: "Operations runtime summary" });
    expect(runtimeStrip.querySelectorAll(".studio-bento-spark svg").length).toBeGreaterThanOrEqual(
      1,
    );
  });

  it("renders live graph growth series when metrics samples are available", () => {
    render(
      <OperationsPage
        model={{
          ...demoModel,
          series: {
            ...demoModel.series,
            graphNodes: [41000, 41120],
            graphEdges: [128000, 129200],
          },
        }}
      />,
    );

    expect(screen.getByText("Graph growth")).toBeInTheDocument();
    expect(screen.getByText("41.1k nodes · 129.2k edges")).toBeInTheDocument();
  });

  it("keeps demo-only metric decorations out of live Operations", () => {
    render(<OperationsPage model={{ ...demoModel, source: "live" }} />);

    expect(screen.getByText("Metric contract pending")).toBeInTheDocument();
    expect(screen.getByText("No source-backed contract yet")).toBeInTheDocument();
    expect(
      screen.getByText(
        /write-throughput, cache-hit, and vulnerability-feed intake.*until source-backed contracts are defined\./,
      ),
    ).toBeInTheDocument();
    expect(screen.queryByText(/#2216/)).not.toBeInTheDocument();
  });

  it("shows 'no history yet' placeholder when metrics source is configured but has no samples", () => {
    render(
      <OperationsPage
        model={{
          ...demoModel,
          series: { ...emptySeries, metricsConfigured: true },
        }}
      />,
    );

    expect(
      screen.getAllByText(/Trend history appears when the metrics source has recent samples/),
    ).not.toHaveLength(0);
    expect(screen.queryByText(/Metrics source not configured/)).not.toBeInTheDocument();
  });

  it("shows explicit 'not configured' message when metrics source is absent", () => {
    render(
      <OperationsPage
        model={{
          ...demoModel,
          series: { ...emptySeries, metricsConfigured: false },
        }}
      />,
    );

    const notConfigured = screen.getAllByText(/Metrics source not configured/);
    expect(notConfigured.length).toBeGreaterThan(0);
    expect(
      screen.queryByText(/Trend history appears when the metrics source has recent samples/),
    ).not.toBeInTheDocument();
  });

  it("renders ArgoCD deployed workloads grid when apps are present", () => {
    render(<OperationsPage model={demoModel} />);

    expect(screen.getByText("ArgoCD deployed workloads")).toBeInTheDocument();
    expect(screen.getByText(/4 apps/)).toBeInTheDocument();
    expect(screen.getByText(/3 source-indexed/)).toBeInTheDocument();
    expect(screen.getByText("checkout-app")).toBeInTheDocument();
    expect(screen.getByText("external-app")).toBeInTheDocument();
  });

  it("renders indexed and not-indexed pills for ArgoCD apps", () => {
    render(<OperationsPage model={demoModel} />);

    const indexedPills = screen.getAllByText("indexed");
    const notIndexedPills = screen.getAllByText("not indexed");
    expect(indexedPills.length).toBe(3);
    expect(notIndexedPills.length).toBe(1);
  });

  it("shows empty ArgoCD state for live source with live provenance but zero apps", () => {
    render(
      <OperationsPage
        model={{
          ...demoModel,
          source: "live",
          argoCDApps: [],
          provenance: { ...demoModel.provenance, argoCDApps: "live" },
        }}
      />,
    );

    expect(
      screen.getByText(/No ArgoCD Application or ApplicationSet nodes found/),
    ).toBeInTheDocument();
  });

  it("hides ArgoCD panel for demo source with no apps", () => {
    render(
      <OperationsPage
        model={{
          ...demoModel,
          argoCDApps: [],
          provenance: { ...demoModel.provenance, argoCDApps: "demo" },
        }}
      />,
    );

    expect(screen.queryByText("ArgoCD deployed workloads")).not.toBeInTheDocument();
  });

  it("uses graph backend health copy without stale NornicDB branding and filters ingesters", () => {
    render(<OperationsPage model={demoModel} />);

    expect(screen.getByText(/graph backend health/i)).toBeInTheDocument();
    expect(screen.queryByText(/NornicDB/i)).not.toBeInTheDocument();

    const input = screen.getByLabelText("Filter ingesters");
    fireEvent.change(input, { target: { value: "nonexistent-ingester-xyz" } });
    expect(screen.getByText("No ingesters match this filter.")).toBeInTheDocument();
  });

  it("formats queue and dead-letter KPIs via fmt() and wraps Collector health in an accessible scroll region", () => {
    expect(readFileSync(resolve(__dirname, "OperationsPage.tsx"), "utf8")).toMatch(
      /import\s+["']\.\/liveInventory\.css["'];/,
    );
    const styleEl = document.createElement("style");
    styleEl.textContent = readFileSync(resolve(__dirname, "liveInventory.css"), "utf8");
    document.head.appendChild(styleEl);
    try {
      render(
        <OperationsPage
          model={{
            ...demoModel,
            runtime: {
              ...demoModel.runtime,
              queueOutstanding: 18400,
              inFlight: 1250,
              deadLetters: 2300,
            },
          }}
        />,
      );

      expect(screen.getByText("18.4k")).toBeInTheDocument();
      expect(screen.getByText("1.3k in-flight")).toBeInTheDocument();
      expect(screen.getByText("2.3k")).toBeInTheDocument();

      const region = screen.getByRole("region", { name: "Collector health table" });
      expect(region).toHaveAttribute("tabindex", "0");
      expect(window.getComputedStyle(region).overflowX).toBe("auto");
    } finally {
      styleEl.remove();
    }
  });
});

// The live operations board (issue #5137, plus its #5172 "Top domain
// backlogs" panel) has its own test file colocated with the component:
// pages/operations/OperationsLiveBoard.test.tsx (split out here to keep this
// file under the repo's 500-line cap).
