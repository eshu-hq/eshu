import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

// The Canonical Inventory tab renders the full mocked page of identities.
export const pageTest: PageTest = {
  path: "/cloud?tab=inventory",
  label: "Cloud - Inventory Panel",
  area: "cloud",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector(".cloud-inventory-table tbody tr", { timeout: 10000 });
    const rows = await page.locator(".cloud-inventory-table tbody tr").count();
    if (rows < 2) throw new Error(`canonical inventory rendered only ${rows} rows`);
  },
};
