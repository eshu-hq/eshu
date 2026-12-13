import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

// Runtime tab (default) must render the wire-faithful mock rows through the
// real loaders (#12733): all four surface tiles loaded, multi-cloud rows with
// Graph Explorer pivots, an exact-resource explanation with evidence groups,
// and an inline drift evidence packet. A mock shape drift drops the rows, the
// tiles, or the explanation.
export const CLOUD_DRIFT_SELECTORS = {
  activeTab: '[role="tab"][aria-selected="true"]:has-text("Runtime & unmanaged")',
  explain: 'button:has-text("Explain status for")',
  explanationCards: '.panel:has(h3:text-is("Management explanation")) .evidence-card',
  graphPivots: '.evidence-workbench a[aria-label$=" in Graph Explorer"]',
  loadPacket: 'button:has-text("Load drift evidence packet")',
  multiRows: ".evidence-workbench > .panel:first-child tbody tr:has(.t-name)",
  packet: ".drift-packet-inline .evidence-packet-reader",
  summary:
    '.cloud-drift-summary[data-multi-status="loaded"][data-aws-status="loaded"]' +
    '[data-unmanaged-status="loaded"][data-import-plan-status="loaded"]',
} as const;

export const pageTest: PageTest = {
  path: "/cloud-drift?provider=aws&scope_id=aws:123456789012:us-east-1",
  label: "Cloud Drift",
  area: "cloud",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector(CLOUD_DRIFT_SELECTORS.activeTab, { timeout: 10000 });
    await page.waitForSelector(CLOUD_DRIFT_SELECTORS.summary, { timeout: 10000 });
    await page.waitForSelector(CLOUD_DRIFT_SELECTORS.multiRows, { timeout: 10000 });
    const rows = await page.locator(CLOUD_DRIFT_SELECTORS.multiRows).count();
    if (rows < 4) throw new Error(`cloud drift runtime tab rendered only ${rows} multi-cloud rows`);
    const pivots = await page.locator(CLOUD_DRIFT_SELECTORS.graphPivots).count();
    if (pivots < 4) throw new Error(`cloud drift runtime tab offered only ${pivots} graph pivots`);
    await page.locator(CLOUD_DRIFT_SELECTORS.explain).first().click();
    await page.waitForSelector(CLOUD_DRIFT_SELECTORS.explanationCards, { timeout: 10000 });
    const cards = await page.locator(CLOUD_DRIFT_SELECTORS.explanationCards).count();
    if (cards < 2) throw new Error(`management explanation rendered only ${cards} evidence cards`);
    await page.locator(CLOUD_DRIFT_SELECTORS.loadPacket).first().click();
    await page.waitForSelector(CLOUD_DRIFT_SELECTORS.packet, { timeout: 10000 });
  },
};
