import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

// Drives the /service-story workbench against the wire-faithful route doubles:
// the story + derive graph tab, the derived-lanes table with client-side
// paging, and the context tab's server-capped instance rows (#12802).
export const pageTest: PageTest = {
  path: "/service-story/checkout-service",
  label: "Service Story (specific)",
  area: "service",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector('[data-testid="service-story-graph-tab"]', { timeout: 10000 });

    const tabCount = await page.locator('[role="tablist"] [role="tab"]').count();
    if (tabCount !== 3) {
      throw new Error(`expected 3 Service Story workbench tabs, got ${tabCount}`);
    }
    await page.waitForSelector(".seg-edge", { timeout: 10000 });

    // Tab 2: derived lanes, paged client-side over the bounded packet.
    await page.click("#service-story-tab-lanes");
    await page.waitForSelector('[data-testid="service-story-lanes-list"] tbody tr', {
      timeout: 10000,
    });
    const laneRows = await page
      .locator('[data-testid="service-story-lanes-list"] tbody tr')
      .count();
    if (laneRows !== 25) {
      throw new Error(`expected a 25-row lanes page, got ${laneRows}`);
    }
    await page.click('[aria-label="Derived lanes pagination"] button:has-text("Next")');
    await page.waitForSelector('text="Showing 26–34 of 34"', { timeout: 10000 });

    // Tab 3: context rows, capped by the server at 50 with the pre-cut total shown.
    await page.click("#service-story-tab-context");
    await page.waitForSelector('[data-testid="service-story-context-list"] tbody tr', {
      timeout: 10000,
    });
    await page.waitForSelector('text="Showing 1–25 of 50"', { timeout: 10000 });
    await page.waitForSelector("text=/server cap 50 rows per list/", { timeout: 10000 });
  },
};
