import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

export const pageTest: PageTest = {
  path: "/vulnerabilities/CVE-2024-0001",
  label: "Vuln Detail",
  area: "security",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector(".vuln-page h2", { timeout: 10000 });
    const tabs = await page.locator('[role="tablist"] [role="tab"]').count();
    if (tabs !== 3) throw new Error(`expected 3 vulnerability workbench tabs, found ${tabs}`);

    await page.waitForSelector(".vuln-banner-kev", { timeout: 10000 });
    await page.waitForSelector(".vuln-findings-table tbody tr", { timeout: 10000 });
    const rows = await page.locator(".vuln-findings-table tbody tr").count();
    if (rows < 2) throw new Error(`expected at least 2 vulnerable impact rows, found ${rows}`);

    await page.locator(".vuln-inspect-btn").first().click();
    await page.waitForSelector('[data-testid="vuln-finding-inspector"]', { timeout: 10000 });

    await page.click("#vuln-tab-correlation");
    await page.waitForSelector('[data-testid="vuln-correlation-tab"]', { timeout: 10000 });

    await page.click("#vuln-tab-evidence");
    await page.waitForSelector('[data-testid="vuln-evidence-tab"]', { timeout: 10000 });
    const evidenceTables = await page.locator(".vuln-evidence-table tbody tr").count();
    if (evidenceTables < 2) {
      throw new Error(`expected source & CPE rows in evidence tab, found ${evidenceTables}`);
    }
  },
};
