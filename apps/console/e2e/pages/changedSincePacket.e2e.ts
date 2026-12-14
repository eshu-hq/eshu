import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

export const pageTest: PageTest = {
  path: "/changed-since?tab=packet",
  label: "Changed Since - Packet Comparison",
  area: "graph",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector('[data-testid="changed-since-packet-tab"]', { timeout: 10000 });
    await page.waitForSelector(".changed-since-packet", { timeout: 10000 });

    const hopCount = await page.locator(".changed-since-packet-hop").count();
    if (hopCount < 1) {
      throw new Error(`Packet comparison rendered ${hopCount} evidence hops`);
    }
  },
};
