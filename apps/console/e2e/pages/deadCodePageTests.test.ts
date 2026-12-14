// e2e/pages/deadCodePageTests.test.ts
import type { Page } from "playwright";
import { describe, expect, it } from "vitest";

import { pageTest } from "./deadCode.e2e.ts";
import { allTests } from "../allPageTests.ts";

function stubPage(counts: Readonly<Record<string, number>>): Page {
  return {
    click: async () => undefined,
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

describe("Dead Code workbench E2E page test", () => {
  it("registers the /dead-code page test in allTests", () => {
    expect(pageTest.path).toBe("/dead-code");
    expect(pageTest.label).toBe("Dead Code");
    expect(allTests).toContain(pageTest);
  });

  it("verifies all 3 workbench tabs, tables, and inspectors", async () => {
    const full = {
      ".page-shell": 1,
      '[data-testid="dead-code-scan-tab"]': 1,
      '[role="tablist"] [role="tab"]': 3,
      '[data-testid="dead-code-scan-panel"] tbody tr.cloud-row': 5,
      '[data-testid="dead-code-cross-repo-tab"]': 1,
      '[data-testid="dead-code-cross-repo-panel"] tbody tr': 3,
      '[data-testid="dead-code-cross-repo-inspector"]': 1,
      '[data-testid="dead-code-investigation-tab"]': 1,
      '[data-testid="dead-code-investigation-panel"] tbody tr': 5,
      '[data-testid="dead-code-investigation-inspector"]': 1,
    };
    await expect(pageTest.assert(stubPage(full))).resolves.toBeUndefined();

    await expect(
      pageTest.assert(stubPage({ ...full, '[role="tablist"] [role="tab"]': 1 })),
    ).rejects.toThrow("expected 3 Dead Code workbench tabs");
    await expect(
      pageTest.assert(
        stubPage({ ...full, '[data-testid="dead-code-investigation-inspector"]': 0 }),
      ),
    ).rejects.toThrow('timeout waiting for [data-testid="dead-code-investigation-inspector"]');
  });
});
