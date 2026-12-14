// e2e/pages/serviceStoryPageTests.test.ts
import type { Page } from "playwright";
import { describe, expect, it } from "vitest";

import { pageTest } from "./serviceStoryService.e2e.ts";
import { allTests } from "../allPageTests.ts";

function stubPage(counts: Readonly<Record<string, number>>): Page {
  return {
    click: async () => undefined,
    locator: (selector: string) => ({ count: async () => counts[selector] ?? 0 }),
    waitForSelector: async (selector: string) => {
      if ((counts[selector] ?? 0) > 0) return null;
      throw new Error(`timeout waiting for ${selector}`);
    },
  } as unknown as Page;
}

const FULL: Readonly<Record<string, number>> = {
  ".page-shell": 1,
  ".seg-edge": 1,
  '[data-testid="service-story-graph-tab"]': 1,
  '[role="tablist"] [role="tab"]': 3,
  '[data-testid="service-story-lanes-list"] tbody tr': 25,
  'text="Showing 26–34 of 34"': 1,
  '[data-testid="service-story-context-list"] tbody tr': 25,
  'text="Showing 1–25 of 50"': 1,
  "text=/server cap 50 rows per list/": 1,
};

describe("Service Story workbench E2E page test", () => {
  it("registers the /service-story/checkout-service page test in allTests", () => {
    expect(pageTest.path).toBe("/service-story/checkout-service");
    expect(allTests).toContain(pageTest);
  });

  it("verifies tabs, the 25-row lanes page, and the server-capped context rows", async () => {
    await expect(pageTest.assert(stubPage(FULL))).resolves.toBeUndefined();
    await expect(
      pageTest.assert(stubPage({ ...FULL, '[role="tablist"] [role="tab"]': 2 })),
    ).rejects.toThrow("expected 3 Service Story workbench tabs");
    await expect(
      pageTest.assert(
        stubPage({ ...FULL, '[data-testid="service-story-lanes-list"] tbody tr': 0 }),
      ),
    ).rejects.toThrow("timeout waiting for");
    await expect(
      pageTest.assert(stubPage({ ...FULL, "text=/server cap 50 rows per list/": 0 })),
    ).rejects.toThrow("server cap 50 rows per list");
  });

  it("rejects a lanes page that is not 25 rows", async () => {
    const counts = new Map(Object.entries(FULL));
    const page = {
      click: async () => undefined,
      locator: (selector: string) => ({
        count: async () =>
          selector === '[data-testid="service-story-lanes-list"] tbody tr'
            ? 7
            : (counts.get(selector) ?? 0),
      }),
      waitForSelector: async () => null,
    } as unknown as Page;
    await expect(pageTest.assert(page)).rejects.toThrow("expected a 25-row lanes page, got 7");
  });
});
