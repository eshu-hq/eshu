import type { Page } from "playwright";
import { describe, expect, it } from "vitest";

import { pageTest as correlations } from "./cicdRunCorrelations.e2e.ts";
import { pageTest as runsDeployments } from "./cicdRunsDeployments.e2e.ts";
import { allTests } from "../allPageTests.ts";

interface StubState {
  readonly clicks: string[];
  readonly fills: [string, string][];
}

function stubPage(
  counts: Readonly<Record<string, number>>,
  url = "http://localhost:4173/ci-cd/run-correlations?repository_id=repository%3Acheckout-service&commit_sha=abc123def456&environment=prod",
  state: StubState = { clicks: [], fills: [] },
): Page {
  return {
    click: async (selector: string) => {
      state.clicks.push(selector);
    },
    fill: async (selector: string, value: string) => {
      state.fills.push([selector, value]);
    },
    locator: (selector: string) => ({
      count: async () => counts[selector] ?? 0,
      first: () => ({
        click: async () => {
          state.clicks.push(selector);
        },
      }),
    }),
    url: () => url,
    waitForSelector: async (selector: string) => {
      if ((counts[selector] ?? 0) > 0) return null;
      throw new Error(`timeout waiting for ${selector}`);
    },
  } as unknown as Page;
}

describe("CI/CD workbench E2E page tests", () => {
  it("registers both CI/CD workbench page tests with distinct routes and labels", () => {
    expect(correlations.path).toBe("/ci-cd/run-correlations");
    expect(runsDeployments.path).toBe("/ci-cd/run-correlations?tab=runs");
    expect(allTests).toContain(correlations);
    expect(allTests).toContain(runsDeployments);
    expect(correlations.label).not.toBe(runsDeployments.label);
  });

  it("verifies tabs, correlation anchoring, rows, and inspector on Correlations", async () => {
    const full = {
      ".page-shell": 1,
      ".cicd-truth": 1,
      '[role="tablist"] [role="tab"]': 3,
      ".cicd-table tbody .cicd-row-open": 2,
      '[data-testid="cicd-correlation-inspector"]': 1,
    };
    const state: StubState = { clicks: [], fills: [] };
    await expect(correlations.assert(stubPage(full, undefined, state))).resolves.toBeUndefined();
    expect(state.fills).toEqual([
      ['input[aria-label="Repository id"]', "repository:checkout-service"],
    ]);
    expect(state.clicks).toContain('button:has-text("Review runs")');
    expect(state.clicks).toContain(".cicd-table tbody .cicd-row-open");

    await expect(
      correlations.assert(stubPage({ ...full, '[role="tablist"] [role="tab"]': 2 })),
    ).rejects.toThrow("expected 3 CI/CD workbench tabs");
    await expect(
      correlations.assert(stubPage({ ...full, ".cicd-table tbody .cicd-row-open": 0 })),
    ).rejects.toThrow("timeout waiting for .cicd-table tbody .cicd-row-open");
  });

  it("verifies Runs, Deployments, inspectors, and pivot URL parameters", async () => {
    const full = {
      ".page-shell": 1,
      ".cicd-runs-table tbody .cicd-row-open": 3,
      '[data-testid="cicd-run-inspector"]': 1,
      ".cicd-deployments-table tbody .cicd-row-open": 3,
      '[data-testid="cicd-deployment-inspector"]': 1,
      ".cicd-table tbody .cicd-row-open": 1,
    };
    await expect(runsDeployments.assert(stubPage(full))).resolves.toBeUndefined();

    await expect(
      runsDeployments.assert(stubPage({ ...full, ".cicd-runs-table tbody .cicd-row-open": 1 })),
    ).rejects.toThrow("workflow runs table rendered only 1 rows");
    await expect(
      runsDeployments.assert(
        stubPage({ ...full, ".cicd-deployments-table tbody .cicd-row-open": 1 }),
      ),
    ).rejects.toThrow("deployments table rendered only 1 rows");
    await expect(
      runsDeployments.assert(
        stubPage(full, "http://localhost:4173/ci-cd/run-correlations?tab=deployments"),
      ),
    ).rejects.toThrow("unexpected deployment pivot URL");
  });
});
