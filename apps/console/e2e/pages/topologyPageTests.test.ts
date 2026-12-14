// e2e/pages/topologyPageTests.test.ts
import type { Page } from "playwright";
import { describe, expect, it } from "vitest";

import { pageTest } from "./topology.e2e.ts";
import { allTests } from "../allPageTests.ts";

function stubPage(counts: Readonly<Record<string, number>>): Page {
  return {
    click: async () => undefined,
    locator: (selector: string) => ({
      count: async () => counts[selector] ?? 0,
    }),
    selectOption: async () => [],
    waitForSelector: async (selector: string) => {
      if ((counts[selector] ?? 0) > 0) return null;
      throw new Error(`timeout waiting for ${selector}`);
    },
  } as unknown as Page;
}

describe("Topology workbench E2E page test", () => {
  const full = {
    ".page-shell": 1,
    ".topology-page": 1,
    ".topology-stage .topology-canvas": 1,
    '[aria-label="Topology workbench views"] [role="tab"]': 3,
    '[data-testid="topology-canvas-tab"]': 1,
    '[data-testid="topology-dependencies-tab"]': 1,
    '[data-testid="topology-dependencies-table"] a[href^="/service-story/"]': 3,
    '[data-testid="topology-dependencies-table"] tbody tr': 5,
    '[data-testid="topology-network-tab"]': 1,
    '[data-testid="topology-network-table"] tbody tr': 1,
  };

  it("registers the /topology page test in allTests", () => {
    expect(pageTest.path).toBe("/topology");
    expect(pageTest.label).toBe("Topology");
    expect(allTests).toContain(pageTest);
  });

  it("verifies all three tabs, service canvas, network table, and dependency drill-downs", async () => {
    await expect(pageTest.assert(stubPage(full))).resolves.toBeUndefined();
    await expect(
      pageTest.assert(
        stubPage({ ...full, '[aria-label="Topology workbench views"] [role="tab"]': 2 }),
      ),
    ).rejects.toThrow("expected 3 Topology workbench tabs");
    await expect(
      pageTest.assert(stubPage({ ...full, '[data-testid="topology-network-table"] tbody tr': 0 })),
    ).rejects.toThrow('timeout waiting for [data-testid="topology-network-table"] tbody tr');
    await expect(
      pageTest.assert(
        stubPage({
          ...full,
          '[data-testid="topology-dependencies-table"] a[href^="/service-story/"]': 0,
        }),
      ),
    ).rejects.toThrow("expected at least 1 /service-story/ drill-down link");
  });
});
