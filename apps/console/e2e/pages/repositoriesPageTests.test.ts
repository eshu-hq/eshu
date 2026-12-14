// e2e/pages/repositoriesPageTests.test.ts
import type { Page } from "playwright";
import { describe, expect, it } from "vitest";

import { pageTest } from "./repositories.e2e.ts";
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

describe("Repositories workbench E2E page test", () => {
  const full = {
    ".page-shell": 1,
    '[aria-label="Repositories workbench views"] [role="tab"]': 3,
    ".repo-table tbody tr": 6,
    '[aria-label="Repository inspector"]': 1,
    '[data-testid="repositories-languages-tab"] tbody tr': 25,
    '[data-testid="repositories-languages-tab"] .repo-row-btn': 25,
    '[data-testid="repositories-language-drilldown"]': 1,
    '[data-testid="repositories-manifests-tab"]': 1,
    '[data-testid="repository-manifest-section"] tbody tr': 25,
  };

  it("registers the /repositories page test in allTests", () => {
    expect(pageTest.path).toBe("/repositories");
    expect(pageTest.label).toBe("Repositories");
    expect(allTests).toContain(pageTest);
  });

  it("verifies the three tabs, directory inspector, language drilldown, and manifests", async () => {
    await expect(pageTest.assert(stubPage(full))).resolves.toBeUndefined();
    await expect(
      pageTest.assert(
        stubPage({ ...full, '[aria-label="Repositories workbench views"] [role="tab"]': 2 }),
      ),
    ).rejects.toThrow("expected 3 Repositories workbench tabs");
    await expect(pageTest.assert(stubPage({ ...full, ".repo-table tbody tr": 1 }))).rejects.toThrow(
      "Repository directory rendered only 1 rows",
    );
    await expect(
      pageTest.assert(stubPage({ ...full, '[data-testid="repositories-language-drilldown"]': 0 })),
    ).rejects.toThrow('timeout waiting for [data-testid="repositories-language-drilldown"]');
    await expect(
      pageTest.assert(
        stubPage({ ...full, '[data-testid="repository-manifest-section"] tbody tr': 0 }),
      ),
    ).rejects.toThrow("timeout waiting for");
  });
});
