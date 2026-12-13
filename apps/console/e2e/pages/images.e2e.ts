import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

export const pageTest: PageTest = {
  path: "/images",
  label: "Images",
  area: "cloud",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector(".table-scroll .tbl.wide tbody .t-name", { timeout: 10000 });

    const tabCount = await page.locator('[role="tablist"] [role="tab"]').count();
    if (tabCount !== 3) {
      throw new Error(`expected 3 Container Images workbench tabs, got ${tabCount}`);
    }

    const imgRows = await page.locator("#images-panel-inventory .tbl.wide tbody tr").count();
    if (imgRows < 2) {
      throw new Error(`OCI inventory table rendered only ${imgRows} rows`);
    }

    await page
      .locator('#images-panel-inventory .tbl.wide tbody button:has-text("Inspect")')
      .first()
      .click();
    await page.waitForSelector('[data-testid="images-inventory-inspector"]', { timeout: 10000 });

    await page.click('button:has-text("View tag history")');
    await page.waitForSelector("#images-panel-tag-history .tbl.wide tbody tr", { timeout: 10000 });
    if (!page.url().includes("tab=tag-history") || !page.url().includes("repository_id=")) {
      throw new Error(`unexpected tag-history pivot URL: ${page.url()}`);
    }

    await page.click("#images-tab-identities");
    await page.waitForSelector('[data-testid="images-identities-tab"]', { timeout: 10000 });
    await page.waitForSelector("#images-panel-identities .tbl.wide tbody tr", { timeout: 10000 });
  },
};
