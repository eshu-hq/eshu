import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

export const pageTest: PageTest = {
  path: "/ci-cd/run-correlations?tab=runs",
  label: "CI/CD Runs & Deployments",
  area: "operations",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector(".cicd-runs-table tbody .cicd-row-open", { timeout: 10000 });
    const runRows = await page.locator(".cicd-runs-table tbody .cicd-row-open").count();
    if (runRows < 2) throw new Error(`workflow runs table rendered only ${runRows} rows`);

    // Open run inspector.
    await page.locator(".cicd-runs-table tbody .cicd-row-open").first().click();
    await page.waitForSelector('[data-testid="cicd-run-inspector"]', { timeout: 10000 });

    // Switch to Deployments tab and verify rows + production badge + inspector.
    await page.click('button[role="tab"]:has-text("Deployments")');
    await page.waitForSelector(".cicd-deployments-table tbody .cicd-row-open", { timeout: 10000 });
    const depRows = await page.locator(".cicd-deployments-table tbody .cicd-row-open").count();
    if (depRows < 2) throw new Error(`deployments table rendered only ${depRows} rows`);

    await page.locator(".cicd-deployments-table tbody .cicd-row-open").first().click();
    await page.waitForSelector('[data-testid="cicd-deployment-inspector"]', { timeout: 10000 });

    // Pivot back to Correlations tab from the deployment inspector and assert URL params.
    await page.click('[data-testid="cicd-deployment-inspector"] button:has-text("Correlate")');
    await page.waitForSelector(".cicd-table tbody .cicd-row-open", { timeout: 10000 });
    const pivoted = new URL(page.url());
    if (
      pivoted.searchParams.get("repository_id") !== "repository:checkout-service" ||
      pivoted.searchParams.get("commit_sha") !== "abc123def456" ||
      pivoted.searchParams.get("environment") !== "prod" ||
      pivoted.searchParams.get("tab") !== null
    ) {
      throw new Error(`unexpected deployment pivot URL: ${pivoted.pathname}${pivoted.search}`);
    }
  },
};
