import type { Page } from "playwright";
import { describe, expect, it } from "vitest";

import { pageTest as cloud } from "./cloud.e2e.ts";
import { pageTest as inventory } from "./cloudInventoryPanel.e2e.ts";
import { pageTest as topology } from "./cloudTopology.e2e.ts";

// stubPage answers waitForSelector for the selectors present in `counts` and
// rejects the rest, and reports `counts` from locator().count(), so each Cloud
// page check can be driven without a browser.
function stubPage(counts: Readonly<Record<string, number>>): Page {
  return {
    waitForSelector: async (selector: string) => {
      if ((counts[selector] ?? 0) > 0) return null;
      throw new Error(`timeout waiting for ${selector}`);
    },
    locator: (selector: string) => ({ count: async () => counts[selector] ?? 0 }),
  } as unknown as Page;
}

const ROWS = ".cloud-resources-table tbody .cloud-row-open";
const FLEET = '.cloud-fleet .studio-bento-tile:has-text("fleet total in scope")';
const INVENTORY_ROWS = ".cloud-inventory-table tbody tr";

describe("Cloud workbench page checks", () => {
  it("target each tab by URL", () => {
    expect(cloud.path).toBe("/cloud");
    expect(inventory.path).toBe("/cloud?tab=inventory");
    expect(topology.path).toBe("/cloud?tab=topology");
    expect(new Set([cloud.label, inventory.label, topology.label]).size).toBe(3);
  });

  it("require rendered resource rows and the fleet total on Resources", async () => {
    await expect(
      cloud.assert(stubPage({ ".page-shell": 1, [ROWS]: 5, [FLEET]: 1 })),
    ).resolves.toBeUndefined();
    await expect(cloud.assert(stubPage({ ".page-shell": 1, [FLEET]: 1 }))).rejects.toThrow(ROWS);
    await expect(
      cloud.assert(stubPage({ ".page-shell": 1, [ROWS]: 1, [FLEET]: 1 })),
    ).rejects.toThrow("rendered only 1 rows");
    await expect(cloud.assert(stubPage({ ".page-shell": 1, [ROWS]: 5 }))).rejects.toThrow(
      "fleet total",
    );
  });

  it("require a full inventory page and a rendered topology canvas", async () => {
    await expect(
      inventory.assert(stubPage({ ".page-shell": 1, [INVENTORY_ROWS]: 5 })),
    ).resolves.toBeUndefined();
    await expect(
      inventory.assert(stubPage({ ".page-shell": 1, [INVENTORY_ROWS]: 1 })),
    ).rejects.toThrow("rendered only 1 rows");
    await expect(
      topology.assert(stubPage({ ".page-shell": 1, ".cloud-topology .gcanvas-svg": 1 })),
    ).resolves.toBeUndefined();
    await expect(topology.assert(stubPage({ ".page-shell": 1 }))).rejects.toThrow("gcanvas-svg");
  });
});
