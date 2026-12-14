import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

const TABS = '[aria-label="Relationships workbench views"] [role="tab"]';
const EDGES_TAB = '[data-testid="relationships-edges-tab"]';
const EDGES_ROWS = '[data-testid="relationships-edges-tab"] tbody tr.rel-edge-row';

export const pageTest: PageTest = {
  path: "/relationships",
  label: "Relationships",
  area: "graph",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector(TABS, { timeout: 10000 });
    const tabCount = await page.locator(TABS).count();
    if (tabCount !== 2) {
      throw new Error(`expected 2 Relationships workbench tabs, got ${tabCount}`);
    }

    // Tab 1: Relationship Catalog verb list + inline concrete-edge preview
    await page.waitForSelector(".rel-verb-row", { timeout: 10000 });
    const verbRows = await page.locator(".rel-verb-row").count();
    if (verbRows < 3) {
      throw new Error(`Relationship catalog rendered only ${verbRows} verb rows`);
    }
    await page.locator(".rel-verb-row").first().click();
    await page.waitForSelector(".rel-edge-row", { timeout: 10000 });

    // Tab 2: Lazy-mounted Sampled Edges cursor-paginated table
    await page.click("#relationships-tab-edges");
    await page.waitForSelector(EDGES_TAB, { timeout: 10000 });
    await page.waitForSelector(EDGES_ROWS, { timeout: 10000 });
    const edgeRows = await page.locator(EDGES_ROWS).count();
    if (edgeRows < 2) {
      throw new Error(`Sampled edges rendered only ${edgeRows} rows`);
    }
  },
};
