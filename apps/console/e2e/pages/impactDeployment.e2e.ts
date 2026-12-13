import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

// Deployment chain tab (#12722): the lazy tab must render the mocked trace
// narrative and at least one graph-inspect pivot.
export const IMPACT_DEPLOYMENT_SELECTORS = {
  activeTab: '[role="tab"][aria-selected="true"]:has-text("Deployment chain")',
  inspect: '#impact-panel-deployment button[aria-label^="Inspect "]',
  narrative: "#impact-panel-deployment .impact-narrative",
} as const;

export const pageTest: PageTest = {
  path: "/impact?kind=service&target=checkout-service&tab=deployment",
  label: "Impact - Deployment chain",
  area: "graph",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector(IMPACT_DEPLOYMENT_SELECTORS.activeTab, { timeout: 10000 });
    await page.waitForSelector(IMPACT_DEPLOYMENT_SELECTORS.narrative, { timeout: 10000 });
    const pivots = await page.locator(IMPACT_DEPLOYMENT_SELECTORS.inspect).count();
    if (pivots < 1) throw new Error("impact deployment tab rendered no inspect pivots");
  },
};
