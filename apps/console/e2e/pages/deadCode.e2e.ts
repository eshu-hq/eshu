import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

export const pageTest: PageTest = {
  path: "/dead-code",
  label: "Dead Code",
  area: "graph",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector('[data-testid="dead-code-scan-tab"]', { timeout: 10000 });

    const tabCount = await page.locator('[role="tablist"] [role="tab"]').count();
    if (tabCount !== 3) {
      throw new Error(`expected 3 Dead Code workbench tabs, got ${tabCount}`);
    }

    // Tab 1: Repository Dead Code Scan table renders rows
    await page.waitForSelector('[data-testid="dead-code-scan-panel"] tbody tr.cloud-row', {
      timeout: 10000,
    });
    const scanRows = await page
      .locator('[data-testid="dead-code-scan-panel"] tbody tr.cloud-row')
      .count();
    if (scanRows < 2) {
      throw new Error(`Dead-code scan table rendered only ${scanRows} rows`);
    }

    // Tab 2: Cross-Repo Liveness table + inspector
    await page.click("#dead-code-tab-cross-repo");
    await page.waitForSelector('[data-testid="dead-code-cross-repo-tab"]', { timeout: 10000 });
    await page.waitForSelector('[data-testid="dead-code-cross-repo-panel"] tbody tr', {
      timeout: 10000,
    });
    const crossRepoRows = await page
      .locator('[data-testid="dead-code-cross-repo-panel"] tbody tr')
      .count();
    if (crossRepoRows < 2) {
      throw new Error(`Cross-repo liveness table rendered only ${crossRepoRows} rows`);
    }
    await page
      .locator('[data-testid="dead-code-cross-repo-panel"] tbody .dead-code-row-btn')
      .first()
      .click();
    await page.waitForSelector('[data-testid="dead-code-cross-repo-inspector"]', {
      timeout: 10000,
    });

    // Tab 3: Investigation Packet table + inspector
    await page.click("#dead-code-tab-investigate");
    await page.waitForSelector('[data-testid="dead-code-investigation-tab"]', { timeout: 10000 });
    await page.waitForSelector('[data-testid="dead-code-investigation-panel"] tbody tr', {
      timeout: 10000,
    });
    const invRows = await page
      .locator('[data-testid="dead-code-investigation-panel"] tbody tr')
      .count();
    if (invRows < 2) {
      throw new Error(`Investigation packet table rendered only ${invRows} rows`);
    }
    await page
      .locator('[data-testid="dead-code-investigation-panel"] tbody .dead-code-row-btn')
      .first()
      .click();
    await page.waitForSelector('[data-testid="dead-code-investigation-inspector"]', {
      timeout: 10000,
    });
  },
};
