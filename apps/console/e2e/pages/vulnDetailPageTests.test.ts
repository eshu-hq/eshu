import type { Page } from "playwright";
import { describe, expect, it } from "vitest";

import { allTests } from "../allPageTests.ts";
import { pageTest as vulnDetail } from "./vulnDetail.e2e.ts";
import { pageTest as vulnDetailExact } from "./vulnDetailExact.e2e.ts";
import { pageTest as vulnDetailMedium } from "./vulnDetailMedium.e2e.ts";
import { pageTest as vulnDetailOther } from "./vulnDetailOther.e2e.ts";

interface StubState {
  readonly clicks: string[];
}

function stubPage(
  counts: Readonly<Record<string, number>>,
  state: StubState = { clicks: [] },
): Page {
  return {
    click: async (selector: string) => {
      state.clicks.push(selector);
    },
    locator: (selector: string) => ({
      count: async () => counts[selector] ?? 0,
      first: () => ({
        click: async () => {
          state.clicks.push(selector);
        },
      }),
    }),
    waitForSelector: async (selector: string) => {
      if ((counts[selector] ?? 0) > 0) return null;
      throw new Error(`timeout waiting for ${selector}`);
    },
  } as unknown as Page;
}

describe("Vulnerability Detail Workbench E2E page tests", () => {
  it("registers all four vulnerability detail E2E tests in allTests", () => {
    expect(allTests).toContain(vulnDetail);
    expect(allTests).toContain(vulnDetailExact);
    expect(allTests).toContain(vulnDetailMedium);
    expect(allTests).toContain(vulnDetailOther);
  });

  it("verifies KEV banner, impact rows, inspector, correlation, and evidence tabs on CVE-2024-0001", async () => {
    const full = {
      ".page-shell": 1,
      ".vuln-page h2": 1,
      '[role="tablist"] [role="tab"]': 3,
      ".vuln-banner-kev": 1,
      ".vuln-findings-table tbody tr": 2,
      ".vuln-inspect-btn": 2,
      '[data-testid="vuln-finding-inspector"]': 1,
      '[data-testid="vuln-correlation-tab"]': 1,
      '[data-testid="vuln-evidence-tab"]': 1,
      ".vuln-evidence-table tbody tr": 3,
    };
    const state: StubState = { clicks: [] };
    await expect(vulnDetail.assert(stubPage(full, state))).resolves.toBeUndefined();
    expect(state.clicks).toContain(".vuln-inspect-btn");
    expect(state.clicks).toContain("#vuln-tab-correlation");
    expect(state.clicks).toContain("#vuln-tab-evidence");

    await expect(
      vulnDetail.assert(stubPage({ ...full, '[role="tablist"] [role="tab"]': 2 })),
    ).rejects.toThrow("expected 3 vulnerability workbench tabs");
    await expect(
      vulnDetail.assert(stubPage({ ...full, ".vuln-findings-table tbody tr": 1 })),
    ).rejects.toThrow("expected at least 2 vulnerable impact rows");
    await expect(
      vulnDetail.assert(stubPage({ ...full, ".vuln-evidence-table tbody tr": 1 })),
    ).rejects.toThrow("expected source & CPE rows in evidence tab");
  });

  it("verifies GHSA-mapped correlation, medium truncation notice, and GHSA-only empty correlation", async () => {
    await expect(
      vulnDetailExact.assert(
        stubPage({
          ".page-shell": 1,
          ".vuln-page h2": 1,
          ".vuln-findings-table tbody tr": 1,
          '[role="tablist"] [role="tab"]': 3,
          '[data-testid="vuln-correlation-tab"]': 1,
        }),
      ),
    ).resolves.toBeUndefined();

    await expect(
      vulnDetailMedium.assert(
        stubPage({
          ".page-shell": 1,
          ".vuln-page h2": 1,
          ".vuln-banner-info": 1,
          ".vuln-findings-table tbody tr": 1,
          ".stat-tile": 4,
        }),
      ),
    ).resolves.toBeUndefined();

    await expect(
      vulnDetailOther.assert(
        stubPage({
          ".page-shell": 1,
          ".vuln-page h2": 1,
          ".vuln-findings-table tbody tr": 1,
          "#vuln-panel-correlation .empty": 1,
        }),
      ),
    ).resolves.toBeUndefined();
  });
});
