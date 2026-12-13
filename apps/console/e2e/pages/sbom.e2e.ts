import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

export const pageTest: PageTest = {
  path: "/sbom",
  label: "SBOM",
  area: "security",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector('[aria-label="SBOM evidence workbench"] tbody .t-name', {
      timeout: 10000,
    });

    const tabCount = await page.locator('[role="tablist"] [role="tab"]').count();
    if (tabCount !== 3) {
      throw new Error(`expected 3 SBOM workbench tabs, got ${tabCount}`);
    }

    const subjectRows = await page
      .locator('[aria-label="SBOM evidence workbench"] tbody .t-name')
      .count();
    if (subjectRows < 2) {
      throw new Error(`SBOM subjects table rendered only ${subjectRows} rows`);
    }

    await page.locator('[aria-label="SBOM evidence workbench"] tbody .t-name').first().click();
    await page.waitForSelector('[data-testid="sbom-attachment-card"]', { timeout: 10000 });

    await page.click("#sbom-tab-components");
    await page.waitForSelector('[data-testid="sbom-components-tab"]', { timeout: 10000 });
    await page.waitForSelector("#sbom-panel-components .tbl.wide tbody tr", { timeout: 10000 });
    const compRows = await page.locator("#sbom-panel-components .tbl.wide tbody tr").count();
    if (compRows < 2) {
      throw new Error(`SBOM components table rendered only ${compRows} rows`);
    }

    await page
      .locator('#sbom-panel-components .tbl.wide tbody button:has-text("Inspect")')
      .first()
      .click();
    await page.waitForSelector('[data-testid="sbom-component-inspector"]', { timeout: 10000 });

    await page.click('button:has-text("Inspect subject attachments")');
    await page.waitForSelector('[data-testid="sbom-attachments-tab"]', { timeout: 10000 });
    await page.waitForSelector("#sbom-panel-attachments .tbl.wide tbody tr", { timeout: 10000 });
    if (!page.url().includes("tab=attachments") || !page.url().includes("subject_digest=")) {
      throw new Error(`unexpected attachments pivot URL: ${page.url()}`);
    }
  },
};
