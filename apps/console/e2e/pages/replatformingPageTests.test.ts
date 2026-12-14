// e2e/pages/replatformingPageTests.test.ts
import type { Page } from "playwright";
import { describe, expect, it } from "vitest";

import { pageTest } from "./replatforming.e2e.ts";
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

describe("Replatforming workbench E2E page test", () => {
  it("registers the anchored /replatforming page test in allTests", () => {
    expect(pageTest.path).toBe("/replatforming?scope_kind=account&account_id=123456789012");
    expect(allTests).toContain(pageTest);
  });

  it("verifies all 5 tabs, truncation disclosure, and no error banners", async () => {
    const full = {
      ".page-shell": 1,
      "form.replatforming-query-panel": 1,
      '[role="tablist"] [role="tab"]': 5,
      '[data-testid="replatforming-rollups-tab"] .replatforming-truth': 1,
      '[data-testid="replatforming-rollups-tab"] .replatforming-truncated': 1,
      '[data-testid="replatforming-plans-tab"] tbody tr': 100,
      '[data-testid="replatforming-ownership-tab"] .replatforming-packets > div': 100,
      '[data-testid="replatforming-posture-tab"]': 1,
      '[data-testid="replatforming-migration-tab"]': 1,
      ".replatforming-page .src-err": 0,
    };
    await expect(pageTest.assert(stubPage(full))).resolves.toBeUndefined();

    await expect(
      pageTest.assert(stubPage({ ...full, '[role="tablist"] [role="tab"]': 3 })),
    ).rejects.toThrow("expected 5 Replatforming workbench tabs");
    await expect(
      pageTest.assert(stubPage({ ...full, '[data-testid="replatforming-plans-tab"] tbody tr': 1 })),
    ).rejects.toThrow("Migration plan table rendered only 1 rows");
    await expect(
      pageTest.assert(stubPage({ ...full, ".replatforming-page .src-err": 1 })),
    ).rejects.toThrow("rendered 1 error banners");
  });
});
