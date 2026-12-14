import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

export const pageTest: PageTest = {
  path: "/findings",
  label: "Findings",
  area: "security",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector(
      '.findings-summary[data-source-ready="true"] ~ .panel [data-finding-row]',
      {
        timeout: 10000,
      },
    );

    const tabCount = await page.locator('[role="tablist"] [role="tab"]').count();
    if (tabCount !== 4) {
      throw new Error(`expected 4 Findings workbench tabs, got ${tabCount}`);
    }

    // Tab 2: Cloud Security Findings summary + list + inspector
    await page.click("#findings-tab-cloud");
    await page.waitForSelector('[data-testid="findings-cloud-tab"]', { timeout: 10000 });
    await page.waitForSelector("#findings-panel-cloud .tbl.wide tbody tr", { timeout: 10000 });
    const cloudRows = await page.locator("#findings-panel-cloud .tbl.wide tbody tr").count();
    if (cloudRows < 2) {
      throw new Error(`Cloud findings table rendered only ${cloudRows} rows`);
    }
    await page
      .locator('#findings-panel-cloud .tbl.wide tbody button:has-text("Inspect")')
      .first()
      .click();
    await page.waitForSelector('[data-testid="cloud-finding-inspector"]', { timeout: 10000 });

    // Tab 3: Code Scanning alerts + inspector
    await page.click("#findings-tab-code");
    await page.waitForSelector('[data-testid="findings-code-scanning-tab"]', { timeout: 10000 });
    await page.waitForSelector("#findings-panel-code .tbl.wide tbody tr", { timeout: 10000 });
    const codeRows = await page.locator("#findings-panel-code .tbl.wide tbody tr").count();
    if (codeRows < 2) {
      throw new Error(`Code scanning table rendered only ${codeRows} rows`);
    }
    await page
      .locator('#findings-panel-code .tbl.wide tbody button:has-text("Inspect")')
      .first()
      .click();
    await page.waitForSelector('[data-testid="code-scanning-inspector"]', { timeout: 10000 });

    // Tab 4: Secret Scanning metadata-only banner + alerts + inspector
    await page.click("#findings-tab-secrets");
    await page.waitForSelector('[data-testid="findings-secret-scanning-tab"]', { timeout: 10000 });
    await page.waitForSelector(".findings-metadata-banner", { timeout: 10000 });
    await page.waitForSelector("#findings-panel-secrets .tbl.wide tbody tr", { timeout: 10000 });
    const secretRows = await page.locator("#findings-panel-secrets .tbl.wide tbody tr").count();
    if (secretRows < 2) {
      throw new Error(`Secret scanning table rendered only ${secretRows} rows`);
    }
    await page
      .locator('#findings-panel-secrets .tbl.wide tbody button:has-text("Inspect")')
      .first()
      .click();
    await page.waitForSelector('[data-testid="secret-scanning-inspector"]', { timeout: 10000 });
  },
};
