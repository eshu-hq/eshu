import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

export const pageTest: PageTest = {
  path: "/vulnerabilities/CVE-2024-medium",
  label: "Vuln Detail (medium)",
  area: "security",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector(".vuln-page h2", { timeout: 10000 });
    // Bounded truncation disclosure banner is rendered for the 64-CPE advisory.
    await page.waitForSelector(".vuln-banner-info", { timeout: 10000 });
    await page.waitForSelector(".vuln-findings-table tbody tr", { timeout: 10000 });
    const tiles = await page.locator(".stat-tile").count();
    if (tiles < 4) throw new Error(`expected 4 KPI stat tiles, found ${tiles}`);
  },
};
