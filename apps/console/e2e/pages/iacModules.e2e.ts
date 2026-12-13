import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

// Module catalog tab (#12728): the lazy tab must render mocked module
// declarations with blast-radius pivots and a resolved internal repository.
export const IAC_MODULES_SELECTORS = {
  activeTab: '[role="tab"][aria-selected="true"]:has-text("Module catalog")',
  blastRadius: '#iac-panel-modules a[href^="/impact?kind=terraform_module"]',
  resolvedRepo: '#iac-panel-modules a[href="/repositories/repository%3Aplatform-modules/source"]',
  summary: "#iac-panel-modules .iac-catalog-summary",
} as const;

export const pageTest: PageTest = {
  path: "/iac?tab=modules",
  label: "IaC - Module catalog",
  area: "cloud",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector(IAC_MODULES_SELECTORS.activeTab, { timeout: 10000 });
    await page.waitForSelector(IAC_MODULES_SELECTORS.summary, { timeout: 10000 });
    await page.waitForSelector(IAC_MODULES_SELECTORS.resolvedRepo, { timeout: 10000 });
    const pivots = await page.locator(IAC_MODULES_SELECTORS.blastRadius).count();
    if (pivots < 3)
      throw new Error(`iac module catalog rendered only ${pivots} blast-radius pivots`);
  },
};
