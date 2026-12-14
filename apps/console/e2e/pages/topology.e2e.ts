import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

const TABS = '[aria-label="Topology workbench views"] [role="tab"]';

export const pageTest: PageTest = {
  path: "/topology",
  label: "Topology",
  area: "graph",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector(".topology-page", { timeout: 10000 });
    await page.waitForSelector(TABS, { timeout: 10000 });
    const tabCount = await page.locator(TABS).count();
    if (tabCount !== 4) {
      throw new Error(`expected 4 Topology workbench tabs, got ${tabCount}`);
    }

    // Tab 1: Service Topology Canvas + service selector
    await page.waitForSelector(".topology-stage .topology-canvas", { timeout: 10000 });
    await page.selectOption('select[aria-label="Service"]', "payments-api");
    await page.waitForSelector('[data-testid="topology-canvas-tab"]', { timeout: 10000 });

    // Tab 2: Network Paths & Entrypoints
    await page.click("#topology-tab-network");
    await page.waitForSelector('[data-testid="topology-network-tab"]', { timeout: 10000 });
    await page.waitForSelector('[data-testid="topology-network-table"] tbody tr', {
      timeout: 10000,
    });

    // Tab 3: Upstream & Downstream Dependencies + repository drill-down links
    await page.click("#topology-tab-dependencies");
    await page.waitForSelector('[data-testid="topology-dependencies-tab"]', { timeout: 10000 });
    await page.waitForSelector('[data-testid="topology-dependencies-table"] tbody tr', {
      timeout: 10000,
    });
    const drilldownCount = await page
      .locator('[data-testid="topology-dependencies-table"] a[href^="/repositories/"]')
      .count();
    if (drilldownCount < 1) {
      throw new Error("expected at least 1 /repositories/ drill-down link in dependencies table");
    }

    // Tab 4: Derived Lanes (POST /api/v0/visualizations/derive)
    await page.click("#topology-tab-derived");
    await page.waitForSelector('[data-testid="topology-derived-tab"]', { timeout: 10000 });
    await page.waitForSelector('[data-testid="topology-derived-table"] tbody tr', {
      timeout: 10000,
    });
  },
};
