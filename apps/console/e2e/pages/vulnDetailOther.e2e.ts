import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

export const pageTest: PageTest = {
  path: "/vulnerabilities/GHSA-yyyy",
  label: "Vuln Detail (GHSA)",
  area: "security",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector(".vuln-page h2", { timeout: 10000 });
    await page.waitForSelector(".vuln-findings-table tbody tr", { timeout: 10000 });
    const rows = await page.locator(".vuln-findings-table tbody tr").count();
    if (rows < 1) throw new Error(`expected impact finding rows for GHSA-yyyy, found ${rows}`);

    // GHSA-yyyy has no mapped CVE: 6-stage correlation tab renders an explicit empty notice.
    await page.click("#vuln-tab-correlation");
    await page.waitForSelector("#vuln-panel-correlation .empty", { timeout: 10000 });
  },
};
