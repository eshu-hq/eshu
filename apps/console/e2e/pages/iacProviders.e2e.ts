import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

// Provider catalog tab (#12728): the lazy tab must render mocked provider
// declarations, including an unlinked applied_state binding and at least one
// exact source link, plus the summary strip.
export const IAC_PROVIDERS_SELECTORS = {
  activeTab: '[role="tab"][aria-selected="true"]:has-text("Provider catalog")',
  rows: "#iac-panel-providers .iac-table tbody tr",
  sourceLinks: '#iac-panel-providers .iac-table a[href^="/repositories/"]',
  stateBinding: '#iac-panel-providers .iac-table :text("State binding")',
  summary: "#iac-panel-providers .iac-catalog-summary",
} as const;

export const pageTest: PageTest = {
  path: "/iac?tab=providers",
  label: "IaC - Provider catalog",
  area: "cloud",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector(IAC_PROVIDERS_SELECTORS.activeTab, { timeout: 10000 });
    await page.waitForSelector(IAC_PROVIDERS_SELECTORS.summary, { timeout: 10000 });
    await page.waitForSelector(IAC_PROVIDERS_SELECTORS.stateBinding, { timeout: 10000 });
    const rows = await page.locator(IAC_PROVIDERS_SELECTORS.rows).count();
    if (rows < 5) throw new Error(`iac provider catalog rendered only ${rows} declarations`);
    const links = await page.locator(IAC_PROVIDERS_SELECTORS.sourceLinks).count();
    if (links < 1) throw new Error("iac provider catalog rendered no source links");
  },
};
