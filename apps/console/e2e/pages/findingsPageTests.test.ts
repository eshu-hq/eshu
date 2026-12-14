// e2e/pages/findingsPageTests.test.ts
import type { Page } from "playwright";
import { describe, expect, it } from "vitest";

import { pageTest } from "./findings.e2e.ts";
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

describe("Findings workbench E2E page test", () => {
  it("registers the /findings page test in allTests", () => {
    expect(pageTest.path).toBe("/findings");
    expect(pageTest.label).toBe("Findings");
    expect(allTests).toContain(pageTest);
  });

  it("verifies all 4 workbench tabs, tables, metadata-only banner, and inspectors", async () => {
    const full = {
      ".page-shell": 1,
      '.findings-summary[data-source-ready="true"] ~ .panel [data-finding-row]': 2,
      '[role="tablist"] [role="tab"]': 4,
      '[data-testid="findings-cloud-tab"]': 1,
      "#findings-panel-cloud .tbl.wide tbody tr": 3,
      '[data-testid="cloud-finding-inspector"]': 1,
      '[data-testid="findings-code-scanning-tab"]': 1,
      "#findings-panel-code .tbl.wide tbody tr": 4,
      '[data-testid="code-scanning-inspector"]': 1,
      '[data-testid="findings-secret-scanning-tab"]': 1,
      ".findings-metadata-banner": 1,
      "#findings-panel-secrets .tbl.wide tbody tr": 3,
      '[data-testid="secret-scanning-inspector"]': 1,
    };
    await expect(pageTest.assert(stubPage(full))).resolves.toBeUndefined();

    await expect(
      pageTest.assert(stubPage({ ...full, '[role="tablist"] [role="tab"]': 3 })),
    ).rejects.toThrow("expected 4 Findings workbench tabs");
    await expect(
      pageTest.assert(stubPage({ ...full, ".findings-metadata-banner": 0 })),
    ).rejects.toThrow("timeout waiting for .findings-metadata-banner");
  });
});
