import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

const TABS = '[aria-label="Nodes workbench views"] [role="tab"]';
const SEARCH = 'input[aria-label="Find a node by name, type or account"]';
const ROWS = '[data-testid="nodes-inventory-tab"] tbody tr';
const PAGER = '[aria-label="Graph entities pagination"]';
const CONTEXT = '[aria-label="Node context"]';

export const pageTest: PageTest = {
  path: "/nodes",
  label: "Nodes",
  area: "graph",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector(TABS, { timeout: 10000 });
    const tabCount = await page.locator(TABS).count();
    if (tabCount !== 2) {
      throw new Error(`expected 2 Nodes workbench tabs, got ${tabCount}`);
    }
    const len = await page.evaluate(
      () => document.querySelector(".page-shell")?.textContent?.trim().length ?? 0,
    );
    if (len < 40) throw new Error(`page rendered only ${len} chars`);

    // Tab 1: kind chip -> server-paged inventory with a Next page.
    await page.waitForSelector(SEARCH, { timeout: 10000 });
    await page.click('[aria-label="Filter by kind"] button:has-text("Services")');
    await page.waitForSelector(ROWS, { timeout: 10000 });
    const rows = await page.locator(ROWS).count();
    if (rows < 2) throw new Error(`Node inventory rendered only ${rows} rows`);
    await page.waitForSelector(PAGER, { timeout: 10000 });
    await page.click(`${PAGER} button:has-text("Next")`);
    await page.waitForSelector(`${PAGER} :text("rows 51–100")`, { timeout: 10000 });
    await page.click(`${PAGER} button:has-text("Previous")`);
    await page.waitForSelector(`${PAGER} :text("rows 1–50")`, { timeout: 10000 });

    // Search narrows the server-side list.
    await page.fill(SEARCH, "payments");
    await page.waitForFunction(
      (selector: string) => document.querySelectorAll(selector).length === 1,
      ROWS,
      { timeout: 10000 },
    );

    // Inspector: selecting a row loads its live context and provenance.
    await page.locator(`${ROWS} .repo-row-btn`).first().click();
    await page.waitForSelector(CONTEXT, { timeout: 10000 });
    await page.waitForSelector('[aria-label="Provenance"]', { timeout: 10000 });

    // Tab 2: the same selection carries into Entity Context & Provenance.
    await page.click("#nodes-tab-context");
    await page.waitForSelector('[data-testid="nodes-context-tab"]', { timeout: 10000 });
    await page.waitForSelector(`${CONTEXT} [aria-label="Relationships"]`, { timeout: 10000 });
  },
};
