import type { Page } from "playwright";
import { describe, expect, it } from "vitest";

import { allTests } from "../allPageTests.ts";
import { pageTest as sbom } from "./sbom.e2e.ts";

interface StubState {
  readonly clicks: string[];
}

function stubPage(
  counts: Readonly<Record<string, number>>,
  url = "http://localhost:4173/sbom?tab=attachments&subject_digest=sha256%3Aaaaa",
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
    url: () => url,
    waitForSelector: async (selector: string) => {
      if ((counts[selector] ?? 0) > 0) return null;
      throw new Error(`timeout waiting for ${selector}`);
    },
  } as unknown as Page;
}

describe("SBOM workbench E2E page test", () => {
  it("registers the /sbom page test in allTests", () => {
    expect(sbom.path).toBe("/sbom");
    expect(sbom.area).toBe("security");
    expect(allTests).toContain(sbom);
  });

  it("verifies 3 tabs, subject drilldown, SBOM components tab, inspector, and attachments pivot", async () => {
    const full = {
      ".page-shell": 1,
      '[aria-label="SBOM evidence workbench"] tbody .t-name': 3,
      '[role="tablist"] [role="tab"]': 3,
      '[data-testid="sbom-attachment-card"]': 2,
      '[data-testid="sbom-components-tab"]': 1,
      "#sbom-panel-components .tbl.wide tbody tr": 6,
      '[data-testid="sbom-component-inspector"]': 1,
      '[data-testid="sbom-attachments-tab"]': 1,
      "#sbom-panel-attachments .tbl.wide tbody tr": 2,
    };
    const state: StubState = { clicks: [] };
    await expect(sbom.assert(stubPage(full, undefined, state))).resolves.toBeUndefined();
    expect(state.clicks).toContain("#sbom-tab-components");
    expect(state.clicks).toContain('button:has-text("Inspect subject attachments")');

    await expect(
      sbom.assert(stubPage({ ...full, '[role="tablist"] [role="tab"]': 2 })),
    ).rejects.toThrow("expected 3 SBOM workbench tabs");

    await expect(
      sbom.assert(stubPage({ ...full, '[aria-label="SBOM evidence workbench"] tbody .t-name': 1 })),
    ).rejects.toThrow("SBOM subjects table rendered only 1 rows");

    await expect(
      sbom.assert(stubPage({ ...full, "#sbom-panel-components .tbl.wide tbody tr": 1 })),
    ).rejects.toThrow("SBOM components table rendered only 1 rows");

    await expect(sbom.assert(stubPage(full, "http://localhost:4173/sbom"))).rejects.toThrow(
      "unexpected attachments pivot URL",
    );
  });
});
