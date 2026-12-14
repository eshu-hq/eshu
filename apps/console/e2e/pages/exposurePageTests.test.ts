// e2e/pages/exposurePageTests.test.ts
import type { Page } from "playwright";
import { describe, expect, it } from "vitest";

import { pageTest } from "./exposure.e2e.ts";
import { allTests } from "../allPageTests.ts";

function stubPage(counts: Readonly<Record<string, number>>): Page {
  return {
    click: async () => undefined,
    fill: async () => undefined,
    locator: (selector: string) => ({
      count: async () => counts[selector] ?? 0,
      first: () => ({ click: async () => undefined }),
    }),
    waitForSelector: async (selector: string) => {
      if ((counts[selector] ?? 0) > 0) return null;
      throw new Error(`timeout waiting for ${selector}`);
    },
  } as unknown as Page;
}

describe("Exposure workbench E2E page test", () => {
  it("registers the /exposure page test in allTests", () => {
    expect(pageTest.path).toBe("/exposure");
    expect(pageTest.label).toBe("Exposure Path");
    expect(allTests).toContain(pageTest);
  });

  it("verifies all 4 workbench tabs, ingress trace, tables, and inspectors", async () => {
    const full = {
      ".page-shell": 1,
      '[data-testid="exposure-ingress-tab"]': 1,
      '[role="tablist"] [role="tab"]': 4,
      ".exposure-result": 1,
      '[data-testid="exposure-compute-tab"]': 1,
      '[data-testid="exposure-compute-list-panel"] tbody tr': 6,
      '[data-testid="exposure-compute-inspector"]': 1,
      '[data-testid="exposure-security-groups-tab"]': 1,
      '[data-testid="exposure-sg-list-panel"] tbody tr': 4,
      '[data-testid="exposure-sg-inspector"]': 1,
      '[data-testid="exposure-edge-tab"]': 1,
      '[data-testid="exposure-edge-dns-panel"] tbody tr': 4,
      '[data-testid="exposure-edge-inspector"]': 1,
    };
    await expect(pageTest.assert(stubPage(full))).resolves.toBeUndefined();

    await expect(
      pageTest.assert(stubPage({ ...full, '[role="tablist"] [role="tab"]': 2 })),
    ).rejects.toThrow("expected 4 Exposure workbench tabs");
    await expect(
      pageTest.assert(stubPage({ ...full, '[data-testid="exposure-edge-inspector"]': 0 })),
    ).rejects.toThrow('timeout waiting for [data-testid="exposure-edge-inspector"]');
  });
});
