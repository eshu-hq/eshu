import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

// Affected entities (default tab) must render both evidence sections through
// the real loaders from wire-faithful mocks (#12722): the truth summary, the
// verified graph-mode switcher, and actionable affected rows. A mock shape
// drift drops the rows or the deployment mode.
export const IMPACT_SELECTORS = {
  activeAffectedTab: '[role="tab"][aria-selected="true"]:has-text("Affected entities")',
  graphModes: '[role="group"][aria-label="Graph mode"] button',
  rowActions: ".impact-row-actions",
  truth: ".impact-truth",
} as const;

export const pageTest: PageTest = {
  path: "/impact?kind=service&target=checkout-service",
  label: "Impact",
  area: "graph",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector(IMPACT_SELECTORS.truth, { timeout: 10000 });
    await page.waitForSelector(IMPACT_SELECTORS.activeAffectedTab, { timeout: 10000 });
    await page.waitForSelector(IMPACT_SELECTORS.rowActions, { timeout: 10000 });
    const rows = await page.locator(IMPACT_SELECTORS.rowActions).count();
    if (rows < 2) throw new Error(`impact affected tab rendered only ${rows} actionable rows`);
    const modes = await page.locator(IMPACT_SELECTORS.graphModes).count();
    if (modes < 2) throw new Error(`impact graph offered only ${modes} graph modes`);
  },
};
