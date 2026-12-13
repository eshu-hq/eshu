import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

export const pageTest: PageTest = {
  path: "/secrets-iam",
  label: "Secrets IAM",
  area: "security",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector(".secrets-iam-scope-prompt", { timeout: 10000 });

    await page.fill('input[aria-label="Scope id"]', "scope-prod");
    await page.click('button:has-text("Load posture")');

    await page.waitForSelector('[data-testid="secrets-iam-grant-posture"]', { timeout: 10000 });
    await page.waitForSelector(".secrets-iam-truth", { timeout: 10000 });

    const tabCount = await page.locator('[role="tablist"] [role="tab"]').count();
    if (tabCount !== 5) {
      throw new Error(`expected 5 Secrets/IAM workbench tabs, got ${tabCount}`);
    }

    await page.click("#secrets-iam-tab-chains");
    await page.waitForSelector("#secrets-iam-panel-chains .secrets-iam-table tbody tr", {
      timeout: 10000,
    });
    const chainRows = await page
      .locator("#secrets-iam-panel-chains .secrets-iam-table tbody tr")
      .count();
    if (chainRows < 2) {
      throw new Error(`trust chains table rendered only ${chainRows} rows`);
    }

    await page
      .locator('#secrets-iam-panel-chains .secrets-iam-table tbody button:has-text("Inspect")')
      .first()
      .click();
    await page.waitForSelector('[data-testid="secrets-iam-chain-inspector"]', { timeout: 10000 });

    await page.click('button:has-text("View access paths")');
    await page.waitForSelector("#secrets-iam-panel-paths .secrets-iam-table tbody tr", {
      timeout: 10000,
    });
    if (!page.url().includes("tab=paths") || !page.url().includes("chain_id=")) {
      throw new Error(`unexpected access-paths pivot URL: ${page.url()}`);
    }

    await page.click("#secrets-iam-tab-privileges");
    await page.waitForSelector("#secrets-iam-panel-privileges .secrets-iam-table tbody tr", {
      timeout: 10000,
    });

    await page.click("#secrets-iam-tab-gaps");
    await page.waitForSelector("#secrets-iam-panel-gaps .secrets-iam-table tbody tr", {
      timeout: 10000,
    });
  },
};
