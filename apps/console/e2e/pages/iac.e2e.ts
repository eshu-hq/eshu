import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

// Resources tab (default) must render the wire-faithful mock rows through the
// real loader (#12728): the authoritative summary total, all five kind chips,
// at least three resource rows, and an inspector with evidence-gated pivots.
// A mock shape drift drops the rows or the summary.
export const IAC_SELECTORS = {
  activeTab: '[role="tab"][aria-selected="true"]:has-text("Resources")',
  inspector: ".iac-inspector",
  kindChips: '[role="group"][aria-label="IaC kinds"] button',
  pivots: ".iac-inspector .iac-pivots a",
  rowOpen: ".iac-row-open",
  rows: ".iac-row",
  summary: '.studio-bento-tile:has-text("current IaC objects")',
} as const;

export const pageTest: PageTest = {
  path: "/iac",
  label: "IaC",
  area: "cloud",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector(IAC_SELECTORS.activeTab, { timeout: 10000 });
    await page.waitForSelector(IAC_SELECTORS.summary, { timeout: 10000 });
    await page.waitForSelector(IAC_SELECTORS.rows, { timeout: 10000 });
    const rows = await page.locator(IAC_SELECTORS.rows).count();
    if (rows < 3) throw new Error(`iac resources tab rendered only ${rows} rows`);
    const kinds = await page.locator(IAC_SELECTORS.kindChips).count();
    if (kinds !== 5) throw new Error(`iac resources tab rendered ${kinds} kind chips, want 5`);
    await page.locator(IAC_SELECTORS.rowOpen).first().click();
    await page.waitForSelector(IAC_SELECTORS.inspector, { timeout: 10000 });
    const pivots = await page.locator(IAC_SELECTORS.pivots).count();
    if (pivots < 3) throw new Error(`iac inspector offered only ${pivots} pivots`);
  },
};
