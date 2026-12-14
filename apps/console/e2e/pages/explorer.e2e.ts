import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

// Drives the /explorer workbench against the wire-faithful route doubles
// (#12816): the default graph tab's search, Load, and Radial controls, the
// Entity Matches tab paged on Go's next_offset, and the Context & Relations
// tab's truncation disclosure.
export const pageTest: PageTest = {
  path: "/explorer",
  label: "Explorer",
  area: "graph",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    const len = await page.evaluate(
      () => document.querySelector(".page-shell")?.textContent?.trim().length ?? 0,
    );
    if (len < 40) throw new Error(`page rendered only ${len} chars`);

    await page.waitForSelector(".explorer-layout", { timeout: 10000 });
    const tabCount = await page.locator('[role="tablist"] [role="tab"]').count();
    if (tabCount !== 3) {
      throw new Error(`expected 3 Explorer workbench tabs, got ${tabCount}`);
    }
    await page.fill('input[placeholder="Entity / symbol / service name…"]', "checkout-service");
    await page.click('role=button[name="Load"]');
    await page.click('role=button[name="Radial"]');
    await page.waitForSelector('.page-shell >> role=heading[name="Inspector"]', {
      timeout: 10000,
    });

    // Tab 2: entity matches, one Go page of 10 at a time.
    await page.click("#explorer-tab-matches");
    await page.fill('input[aria-label="Match name"]', "handleRequest");
    await page.click('role=button[name="Find matches"]');
    // The tab first reads the q the graph search left behind; wait for the
    // handleRequest page itself before counting rows.
    await page.waitForSelector("text=/Showing 1–10 ·/", { timeout: 10000 });
    const matchRows = await page.locator('[data-testid="explorer-matches-list"] tbody tr').count();
    if (matchRows !== 10) {
      throw new Error(`expected a 10-row matches page, got ${matchRows}`);
    }
    await page.click('[aria-label="Entity matches pagination"] button:has-text("Next")');
    await page.waitForSelector("text=/Showing 11–20/", { timeout: 10000 });

    // Tab 3: page two's first match (a complete read under Go's 50-row cap).
    await page.click(
      '[data-testid="explorer-matches-list"] tbody tr >> nth=0 >> text=Open context',
    );
    await page.waitForSelector('[data-testid="explorer-context-list"] tbody tr', {
      timeout: 10000,
    });
    await page.waitForSelector("text=/3 relationships returned \\(server cap 50 rows\\)/", {
      timeout: 10000,
    });
  },
};
