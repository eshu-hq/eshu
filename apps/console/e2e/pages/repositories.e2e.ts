import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

const TABS = '[aria-label="Repositories workbench views"] [role="tab"]';
const LANGUAGES = '[data-testid="repositories-languages-tab"]';
const MANIFESTS = '[data-testid="repositories-manifests-tab"]';
const MANIFEST_ROWS = '[data-testid="repository-manifest-section"] tbody tr';

export const pageTest: PageTest = {
  path: "/repositories",
  label: "Repositories",
  area: "repositories",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector(TABS, { timeout: 10000 });
    const tabCount = await page.locator(TABS).count();
    if (tabCount !== 3) {
      throw new Error(`expected 3 Repositories workbench tabs, got ${tabCount}`);
    }

    // Tab 1: catalog-backed Repository Directory table + inspector
    await page.waitForSelector(".repo-table tbody tr", { timeout: 10000 });
    const repoRows = await page.locator(".repo-table tbody tr").count();
    if (repoRows < 2) {
      throw new Error(`Repository directory rendered only ${repoRows} rows`);
    }
    await page.locator(".repo-table tbody tr").first().click();
    await page.waitForSelector('[aria-label="Repository inspector"]', { timeout: 10000 });

    // Tab 2: offset-paged Language Inventory + by-language drilldown
    await page.click("#repositories-tab-languages");
    await page.waitForSelector(`${LANGUAGES} tbody tr`, { timeout: 10000 });
    const languageRows = await page.locator(`${LANGUAGES} tbody tr`).count();
    if (languageRows < 2) {
      throw new Error(`Language inventory rendered only ${languageRows} rows`);
    }
    await page.locator(`${LANGUAGES} .repo-row-btn`).first().click();
    await page.waitForSelector('[data-testid="repositories-language-drilldown"]', {
      timeout: 10000,
    });

    // Tab 3: keyset-paged Manifest Dependencies for one repository
    await page.click("#repositories-tab-manifests");
    await page.waitForSelector(MANIFESTS, { timeout: 10000 });
    await page.fill('input[aria-label="Manifest repository"]', "checkout-service");
    await page.click('button:has-text("Show dependencies")');
    await page.waitForSelector(MANIFEST_ROWS, { timeout: 10000 });
    const manifestRows = await page.locator(MANIFEST_ROWS).count();
    if (manifestRows < 2) {
      throw new Error(`Manifest dependencies rendered only ${manifestRows} rows`);
    }
  },
};
