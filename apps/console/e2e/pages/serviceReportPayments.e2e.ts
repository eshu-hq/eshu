import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

export const pageTest: PageTest = {
  path: "/service-report/payments-api",
  label: "Service Report (payments-api)",
  area: "service",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector('[role="tablist"]', { timeout: 10000 });
    // The mock investigation packet backs the default packet tab.
    await page.waitForSelector("text=E2E ECS service declaration observed", { timeout: 10000 });
    await page.getByRole("tab", { name: "Evidence Gaps & Raw Sections" }).click();
    await page.waitForSelector("text=Raw packet sections", { timeout: 10000 });
    const len = await page.evaluate(
      () => document.querySelector(".page-shell")?.textContent?.trim().length ?? 0,
    );
    if (len < 40) throw new Error(`page rendered only ${len} chars`);
  },
};
