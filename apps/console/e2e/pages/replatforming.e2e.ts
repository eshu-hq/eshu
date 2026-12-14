import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

// /replatforming workbench (#12820): a deep-linked account anchor loads the
// default Rollups tab only; the lazy Plans and Ownership tabs each load their
// own Go route when selected. The mock serves 240 synthetic findings, so the
// default 100-row page is truncated and Next is live.
export const pageTest: PageTest = {
  path: "/replatforming?scope_kind=account&account_id=123456789012",
  label: "Replatforming",
  area: "service",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector("form.replatforming-query-panel", { timeout: 10000 });

    const tabCount = await page.locator('[role="tablist"] [role="tab"]').count();
    if (tabCount !== 5) {
      throw new Error(`expected 5 Replatforming workbench tabs, got ${tabCount}`);
    }

    // Drift Tab 3: Rollups & Readiness with Go truth and a truncated first page.
    await page.waitForSelector('[data-testid="replatforming-rollups-tab"] .replatforming-truth', {
      timeout: 10000,
    });
    await page.waitForSelector(
      '[data-testid="replatforming-rollups-tab"] .replatforming-truncated',
      {
        timeout: 10000,
      },
    );

    // Drift Tab 4: Import Plans table rows.
    await page.click("#replatforming-tab-plans");
    await page.waitForSelector('[data-testid="replatforming-plans-tab"] tbody tr', {
      timeout: 10000,
    });
    const planRows = await page.locator('[data-testid="replatforming-plans-tab"] tbody tr').count();
    if (planRows < 2) {
      throw new Error(`Migration plan table rendered only ${planRows} rows`);
    }

    // Drift Tab 5: Ownership packets.
    await page.click("#replatforming-tab-ownership");
    await page.waitForSelector(
      '[data-testid="replatforming-ownership-tab"] .replatforming-packets > div',
      {
        timeout: 10000,
      },
    );

    // Tab 1: Rogue & IaC Coverage posture workbench.
    await page.click("#replatforming-tab-posture");
    await page.waitForSelector('[data-testid="replatforming-posture-tab"]', {
      timeout: 10000,
    });

    // Tab 2: Cloud Migration Estimator.
    await page.click("#replatforming-tab-migration");
    await page.waitForSelector('[data-testid="replatforming-migration-tab"]', {
      timeout: 10000,
    });

    const errors = await page.locator(".replatforming-page .src-err").count();
    if (errors > 0) {
      throw new Error(`Replatforming workbench rendered ${errors} error banners`);
    }
  },
};
