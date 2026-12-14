// e2e/pages/relationshipsPageTests.test.ts
import type { Page } from "playwright";
import { describe, expect, it } from "vitest";

import { pageTest } from "./relationships.e2e.ts";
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

describe("Relationships workbench E2E page test", () => {
  const full = {
    ".page-shell": 1,
    '[aria-label="Relationships workbench views"] [role="tab"]': 2,
    ".rel-verb-row": 23,
    ".rel-edge-row": 50,
    '[data-testid="relationships-edges-tab"]': 1,
    '[data-testid="relationships-edges-tab"] tbody tr.rel-edge-row': 50,
  };

  it("registers the /relationships page test in allTests", () => {
    expect(pageTest.path).toBe("/relationships");
    expect(pageTest.label).toBe("Relationships");
    expect(allTests).toContain(pageTest);
  });

  it("verifies both workbench tabs, catalog verb selection, and Sampled Edges table", async () => {
    await expect(pageTest.assert(stubPage(full))).resolves.toBeUndefined();

    await expect(
      pageTest.assert(
        stubPage({ ...full, '[aria-label="Relationships workbench views"] [role="tab"]': 1 }),
      ),
    ).rejects.toThrow("expected 2 Relationships workbench tabs");

    await expect(pageTest.assert(stubPage({ ...full, ".rel-verb-row": 2 }))).rejects.toThrow(
      "Relationship catalog rendered only 2 verb rows",
    );

    await expect(pageTest.assert(stubPage({ ...full, ".rel-edge-row": 0 }))).rejects.toThrow(
      "timeout waiting for .rel-edge-row",
    );

    await expect(
      pageTest.assert(
        stubPage({
          ...full,
          '[data-testid="relationships-edges-tab"] tbody tr.rel-edge-row': 1,
        }),
      ),
    ).rejects.toThrow("Sampled edges rendered only 1 rows");
  });
});
