import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

export const pageTest: PageTest = {
  path: "/exposure",
  label: "Exposure Path",
  area: "security",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector('[data-testid="exposure-ingress-tab"]', { timeout: 10000 });

    const tabCount = await page.locator('[role="tablist"] [role="tab"]').count();
    if (tabCount !== 4) {
      throw new Error(`expected 4 Exposure workbench tabs, got ${tabCount}`);
    }

    // Tab 1: Service Ingress Path trace via catalog service selector
    await page.fill('input[aria-label="Service selection"]', "checkout-service");
    await page.click('button:has-text("Trace ingress")');
    await page.waitForSelector(".exposure-result", { timeout: 10000 });

    // Tab 2: Compute Exposure Posture summary + list + inspector
    await page.click("#exposure-tab-compute");
    await page.waitForSelector('[data-testid="exposure-compute-tab"]', { timeout: 10000 });
    await page.waitForSelector('[data-testid="exposure-compute-list-panel"] tbody tr', {
      timeout: 10000,
    });
    const computeRows = await page
      .locator('[data-testid="exposure-compute-list-panel"] tbody tr')
      .count();
    if (computeRows < 2) {
      throw new Error(`Compute posture table rendered only ${computeRows} rows`);
    }
    await page
      .locator('[data-testid="exposure-compute-list-panel"] tbody .exposure-row-btn')
      .first()
      .click();
    await page.waitForSelector('[data-testid="exposure-compute-inspector"]', { timeout: 10000 });

    // Tab 3: Security Groups table + rule/ENI inspector
    await page.click("#exposure-tab-security-groups");
    await page.waitForSelector('[data-testid="exposure-security-groups-tab"]', { timeout: 10000 });
    await page.waitForSelector('[data-testid="exposure-sg-list-panel"] tbody tr', {
      timeout: 10000,
    });
    const sgRows = await page.locator('[data-testid="exposure-sg-list-panel"] tbody tr').count();
    if (sgRows < 2) {
      throw new Error(`Security groups table rendered only ${sgRows} rows`);
    }
    await page
      .locator('[data-testid="exposure-sg-list-panel"] tbody .exposure-row-btn')
      .first()
      .click();
    await page.waitForSelector('[data-testid="exposure-sg-inspector"]', { timeout: 10000 });

    // Tab 4: Cloudflare Edge DNS + WAF ruleset inspector
    await page.click("#exposure-tab-edge");
    await page.waitForSelector('[data-testid="exposure-edge-tab"]', { timeout: 10000 });
    await page.waitForSelector('[data-testid="exposure-edge-dns-panel"] tbody tr', {
      timeout: 10000,
    });
    const dnsRows = await page.locator('[data-testid="exposure-edge-dns-panel"] tbody tr').count();
    if (dnsRows < 2) {
      throw new Error(`Cloudflare DNS table rendered only ${dnsRows} rows`);
    }
    await page
      .locator('[data-testid="exposure-edge-waf-panel"] tbody .exposure-row-btn')
      .first()
      .click();
    await page.waitForSelector('[data-testid="exposure-edge-inspector"]', { timeout: 10000 });
  },
};
