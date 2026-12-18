import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

// The Resources tab (default) must render the mocked rows through the real
// loader: a wire-shape drift in the mock would drop every row (#12705).
export const pageTest: PageTest = {
  path: "/cloud",
  label: "Cloud",
  area: "cloud",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector(".cloud-resources-table tbody .cloud-row-open", { timeout: 10000 });
    const rows = await page.locator(".cloud-resources-table tbody .cloud-row-open").count();
    if (rows < 2) throw new Error(`cloud resources table rendered only ${rows} rows`);
    await page.waitForSelector('.cloud-fleet .studio-bento-tile:has-text("fleet total in scope")', {
      timeout: 10000,
    });
  },
};
