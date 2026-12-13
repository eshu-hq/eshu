import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

export const pageTest: PageTest = {
  path: "/vulnerabilities/GHSA-xxxx-xxxx-xxxx",
  label: "Vuln Detail (GHSA express)",
  area: "security",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector(".vuln-page h2", { timeout: 10000 });
    await page.waitForSelector(".vuln-findings-table tbody tr", { timeout: 10000 });
    const tabs = await page.locator('[role="tablist"] [role="tab"]').count();
    if (tabs !== 3) throw new Error(`expected 3 vulnerability workbench tabs, found ${tabs}`);

    // GHSA mapped to CVE-2024-5555 resolves its CVE for 6-stage correlation.
    await page.click("#vuln-tab-correlation");
    await page.waitForSelector('[data-testid="vuln-correlation-tab"]', { timeout: 10000 });
  },
};
