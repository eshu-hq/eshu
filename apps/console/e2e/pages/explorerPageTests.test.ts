// e2e/pages/explorerPageTests.test.ts
import type { Page } from "playwright";
import { describe, expect, it } from "vitest";

import { pageTest } from "./explorer.e2e.ts";
import { allTests } from "../allPageTests.ts";

function stubPage(
  counts: Readonly<Record<string, number>>,
  textLength = 120,
): { page: Page; actions: string[] } {
  const actions: string[] = [];
  const page = {
    click: async (selector: string) => {
      actions.push(`click ${selector}`);
    },
    evaluate: async () => textLength,
    fill: async (selector: string, value: string) => {
      actions.push(`fill ${selector}=${value}`);
    },
    locator: (selector: string) => ({ count: async () => counts[selector] ?? 0 }),
    waitForSelector: async (selector: string) => {
      if ((counts[selector] ?? 0) > 0) return null;
      throw new Error(`timeout waiting for ${selector}`);
    },
  } as unknown as Page;
  return { actions, page };
}

const FULL: Readonly<Record<string, number>> = {
  ".page-shell": 1,
  ".explorer-layout": 1,
  '[role="tablist"] [role="tab"]': 3,
  '.page-shell >> role=heading[name="Inspector"]': 1,
  "text=/Showing 1–10 ·/": 1,
  '[data-testid="explorer-matches-list"] tbody tr': 10,
  "text=/Showing 11–20/": 1,
  '[data-testid="explorer-context-list"] tbody tr': 3,
  "text=/3 relationships returned \\(server cap 50 rows\\)/": 1,
};

describe("Explorer workbench E2E page test", () => {
  it("registers the /explorer page test in allTests", () => {
    expect(pageTest.path).toBe("/explorer");
    expect(allTests).toContain(pageTest);
  });

  it("keeps the feature-map interactions and walks all three tabs", async () => {
    const { actions, page } = stubPage(FULL);
    await expect(pageTest.assert(page)).resolves.toBeUndefined();
    expect(actions.slice(0, 3)).toEqual([
      'fill input[placeholder="Entity / symbol / service name…"]=checkout-service',
      'click role=button[name="Load"]',
      'click role=button[name="Radial"]',
    ]);
    expect(actions).toContain("click #explorer-tab-matches");
  });

  it("rejects a missing tab, a short page, and a missing truncation disclosure", async () => {
    await expect(
      pageTest.assert(stubPage({ ...FULL, '[role="tablist"] [role="tab"]': 1 }).page),
    ).rejects.toThrow("expected 3 Explorer workbench tabs, got 1");
    await expect(
      pageTest.assert(
        stubPage({ ...FULL, '[data-testid="explorer-matches-list"] tbody tr': 4 }).page,
      ),
    ).rejects.toThrow("expected a 10-row matches page, got 4");
    await expect(
      pageTest.assert(
        stubPage({ ...FULL, "text=/3 relationships returned \\(server cap 50 rows\\)/": 0 }).page,
      ),
    ).rejects.toThrow("server cap 50 rows");
    await expect(pageTest.assert(stubPage(FULL, 3).page)).rejects.toThrow(
      "page rendered only 3 chars",
    );
  });
});
