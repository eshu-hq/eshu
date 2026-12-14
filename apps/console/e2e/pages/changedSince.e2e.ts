import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

export const pageTest: PageTest = {
  path: "/changed-since",
  label: "Changed Since",
  area: "graph",
  async assert(page: Page): Promise<void> {
    const serviceRequests: string[] = [];
    page.on("request", (req) => {
      const url = req.url();
      if (url.includes("/api/v0/freshness/services/changed-since")) {
        serviceRequests.push(url);
      }
    });

    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector(".changed-since-page", { timeout: 10000 });
    await page.waitForSelector('[data-testid="changed-since-delta-tab"]', { timeout: 10000 });

    const tabCount = await page.locator('[role="tablist"] [role="tab"]').count();
    if (tabCount !== 3) {
      throw new Error(`expected 3 Changed Since workbench tabs, got ${tabCount}`);
    }

    await page.waitForSelector('[data-testid="changed-since-delta-table"] tbody tr', {
      timeout: 10000,
    });
    await page.waitForSelector('[data-testid="changed-since-generations-table"] tbody tr', {
      timeout: 10000,
    });

    if (serviceRequests.length > 0) {
      throw new Error(
        `service tab fired ${serviceRequests.length} request(s) while delta tab was active`,
      );
    }

    // Activate lazy Tab 2 (Service Changes)
    await page.click("#changed-since-tab-service");
    await page.waitForSelector('[data-testid="changed-since-service-tab"]', { timeout: 10000 });

    // Activate lazy Tab 3 (Packet Comparison)
    await page.click("#changed-since-tab-packet");
    await page.waitForSelector('[data-testid="changed-since-packet-tab"]', { timeout: 10000 });
  },
};
