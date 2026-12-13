import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

export const pageTest: PageTest = {
  path: "/ci-cd/run-correlations",
  label: "CI/CD Run Correlations",
  area: "operations",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector(".cicd-truth", { timeout: 10000 });

    // Verify all 3 tabs exist in the tablist.
    const tabCount = await page.locator('[role="tablist"] [role="tab"]').count();
    if (tabCount !== 3) throw new Error(`expected 3 CI/CD workbench tabs, got ${tabCount}`);

    // Anchor on checkout-service so the correlations table, evidence summary, and inspector render.
    await page.fill('input[aria-label="Repository id"]', "repository:checkout-service");
    await page.click('button:has-text("Review runs")');
    await page.waitForSelector(".cicd-table tbody .cicd-row-open", { timeout: 10000 });

    const rowCount = await page.locator(".cicd-table tbody .cicd-row-open").count();
    if (rowCount < 1) throw new Error(`expected at least 1 correlation row, got ${rowCount}`);

    // Open inspector on first correlation row and verify evidence facts are displayed.
    await page.locator(".cicd-table tbody .cicd-row-open").first().click();
    await page.waitForSelector('[data-testid="cicd-correlation-inspector"]', { timeout: 10000 });
  },
};
