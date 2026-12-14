// e2e/pages/nodesPageTests.test.ts
import type { Page } from "playwright";
import { describe, expect, it } from "vitest";

import { pageTest } from "./nodes.e2e.ts";
import { allTests } from "../allPageTests.ts";

function stubPage(counts: Readonly<Record<string, number>>): Page {
  return {
    click: async () => undefined,
    fill: async () => undefined,
    evaluate: async () => 120,
    locator: (selector: string) => ({
      count: async () => counts[selector] ?? 0,
      first: () => ({ click: async () => undefined }),
    }),
    waitForFunction: async () => undefined,
    waitForSelector: async (selector: string) => {
      if ((counts[selector] ?? 0) > 0) return null;
      throw new Error(`timeout waiting for ${selector}`);
    },
  } as unknown as Page;
}

describe("Nodes workbench E2E page test", () => {
  const full = {
    ".page-shell": 1,
    '[aria-label="Nodes workbench views"] [role="tab"]': 2,
    'input[aria-label="Find a node by name, type or account"]': 1,
    '[data-testid="nodes-inventory-tab"] tbody tr': 50,
    '[aria-label="Graph entities pagination"]': 1,
    '[aria-label="Graph entities pagination"] :text("rows 51–100")': 1,
    '[aria-label="Graph entities pagination"] :text("rows 1–50")': 1,
    '[aria-label="Node context"]': 1,
    '[aria-label="Provenance"]': 1,
    '[data-testid="nodes-context-tab"]': 1,
    '[data-testid="nodes-context-tab"] [aria-label="Node context"]': 1,
    '[aria-label="Node context"] [aria-label="Relationships"]': 1,
  };

  it("registers the /nodes page test in allTests", () => {
    expect(pageTest.path).toBe("/nodes");
    expect(pageTest.label).toBe("Nodes");
    expect(allTests).toContain(pageTest);
  });

  it("verifies the two tabs, paged inventory, search, inspector, and context tab", async () => {
    await expect(pageTest.assert(stubPage(full))).resolves.toBeUndefined();
    await expect(
      pageTest.assert(
        stubPage({ ...full, '[aria-label="Nodes workbench views"] [role="tab"]': 1 }),
      ),
    ).rejects.toThrow("expected 2 Nodes workbench tabs");
    await expect(
      pageTest.assert(stubPage({ ...full, '[data-testid="nodes-inventory-tab"] tbody tr': 0 })),
    ).rejects.toThrow("timeout waiting for");
    await expect(
      pageTest.assert(stubPage({ ...full, '[aria-label="Provenance"]': 0 })),
    ).rejects.toThrow('timeout waiting for [aria-label="Provenance"]');
    await expect(
      pageTest.assert(stubPage({ ...full, '[aria-label="Graph entities pagination"]': 0 })),
    ).rejects.toThrow("timeout waiting for");
  });
});
