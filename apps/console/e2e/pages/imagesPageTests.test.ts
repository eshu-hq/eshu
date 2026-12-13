import type { Page } from "playwright";
import { describe, expect, it } from "vitest";

import { allTests } from "../allPageTests.ts";
import { pageTest as images } from "./images.e2e.ts";

interface StubState {
  readonly clicks: string[];
}

function stubPage(
  counts: Readonly<Record<string, number>>,
  url = "http://localhost:4173/images?tab=tag-history&repository_id=oci-registry%3A%2F%2Fghcr.io%2Fsample%2Fcheckout-service&tag=1.4.2",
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

describe("Container Images workbench E2E page test", () => {
  it("registers the /images page test in allTests", () => {
    expect(images.path).toBe("/images");
    expect(images.area).toBe("cloud");
    expect(allTests).toContain(images);
  });

  it("verifies OCI inventory rows, 3 tabs, inspector, tag-history pivot, and reducer identities tab", async () => {
    const full = {
      ".page-shell": 1,
      ".table-scroll .tbl.wide tbody .t-name": 4,
      '[role="tablist"] [role="tab"]': 3,
      "#images-panel-inventory .tbl.wide tbody tr": 4,
      '[data-testid="images-inventory-inspector"]': 1,
      "#images-panel-tag-history .tbl.wide tbody tr": 2,
      '[data-testid="images-identities-tab"]': 1,
      "#images-panel-identities .tbl.wide tbody tr": 2,
    };
    const state: StubState = { clicks: [] };
    await expect(images.assert(stubPage(full, undefined, state))).resolves.toBeUndefined();
    expect(state.clicks).toContain('button:has-text("View tag history")');
    expect(state.clicks).toContain("#images-tab-identities");

    await expect(
      images.assert(stubPage({ ...full, '[role="tablist"] [role="tab"]': 2 })),
    ).rejects.toThrow("expected 3 Container Images workbench tabs");

    await expect(
      images.assert(stubPage({ ...full, "#images-panel-inventory .tbl.wide tbody tr": 1 })),
    ).rejects.toThrow("OCI inventory table rendered only 1 rows");

    await expect(images.assert(stubPage(full, "http://localhost:4173/images"))).rejects.toThrow(
      "unexpected tag-history pivot URL",
    );
  });
});
