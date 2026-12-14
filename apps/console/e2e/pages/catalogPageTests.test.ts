// e2e/pages/catalogPageTests.test.ts
import type { Page } from "playwright";
import { describe, expect, it } from "vitest";

import { pageTest } from "./catalog.e2e.ts";
import { allTests } from "../allPageTests.ts";

function stubPage(counts: Readonly<Record<string, number>>): Page {
  let evalIndex = 0;
  return {
    click: async () => undefined,
    evaluate: async () => {
      evalIndex += 1;
      if (evalIndex === 1) return 120; // page-shell char length
      if (evalIndex === 2) return ""; // initial zoom
      if (evalIndex === 3) return undefined; // installLongValueFixture
      // Overflow measurements for 1024, 1280, 1767, zoom-set, 1280@125%, zoom-restore
      if (evalIndex === 4 || evalIndex === 5 || evalIndex === 8) {
        return {
          documentClientWidth: 1280,
          documentScrollWidth: 1280,
          panelRight: 1240,
          regionClientWidth: 1200,
          regionRight: 1240,
          regionScrollWidth: 1395,
        };
      }
      if (evalIndex === 6) {
        return {
          documentClientWidth: 1767,
          documentScrollWidth: 1767,
          panelRight: 1700,
          regionClientWidth: 1650,
          regionRight: 1700,
          regionScrollWidth: 1650,
        };
      }
      return undefined;
    },
    locator: (selector: string) => ({
      count: async () => counts[selector] ?? 0,
    }),
    setViewportSize: async () => undefined,
    viewportSize: () => ({ height: 900, width: 1440 }),
    waitForSelector: async (selector: string) => {
      if ((counts[selector] ?? 0) > 0) return null;
      throw new Error(`timeout waiting for ${selector}`);
    },
  } as unknown as Page;
}

describe("Catalog workbench E2E page test", () => {
  it("registers the /catalog page test in allTests", () => {
    expect(pageTest.path).toBe("/catalog");
    expect(pageTest.label).toBe("Catalog");
    expect(allTests).toContain(pageTest);
  });

  it("verifies overflow ownership and all 3 workbench tabs", async () => {
    const full = {
      ".page-shell": 1,
      ".catalog-table tbody tr": 4,
      '[role="tablist"] [role="tab"]': 3,
      '[data-testid="catalog-correlations-tab"]': 1,
      '[data-testid="catalog-correlations-tab"] tbody tr': 2,
      '[data-testid="catalog-correlation-inspector"]': 1,
      '[data-testid="catalog-codeowners-tab"]': 1,
      '[data-testid="catalog-codeowners-tab"] tbody tr': 4,
      '[data-testid="catalog-codeowners-inspector"] .catalog-wb-precedence': 1,
    };

    await expect(pageTest.assert(stubPage(full))).resolves.toBeUndefined();

    await expect(
      pageTest.assert(stubPage({ ...full, '[role="tablist"] [role="tab"]': 1 })),
    ).rejects.toThrow("expected 3 Catalog workbench tabs");

    await expect(
      pageTest.assert(
        stubPage({
          ...full,
          '[data-testid="catalog-codeowners-inspector"] .catalog-wb-precedence': 0,
        }),
      ),
    ).rejects.toThrow(
      'timeout waiting for [data-testid="catalog-codeowners-inspector"] .catalog-wb-precedence',
    );
  });
});
