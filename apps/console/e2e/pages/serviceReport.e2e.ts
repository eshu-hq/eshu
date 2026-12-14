import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

export const pageTest: PageTest = {
  path: "/service-report",
  label: "Service Report",
  area: "service",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });

    // Attach the context request spy before reloading /service-report so we
    // genuinely prove Tab 2 issues zero requests while Tab 1 is active.
    const contextRequests: string[] = [];
    page.on("request", (request) => {
      if (request.url().includes("/services/") && request.url().includes("/context")) {
        contextRequests.push(request.url());
      }
    });

    await page.reload({ waitUntil: "networkidle" });
    await page.waitForSelector('[role="tablist"]', { timeout: 10000 });
    const tabs = await page.getByRole("tab").allTextContents();
    for (const label of [
      "Investigation Packet & Citations",
      "Runtime Context & Infrastructure",
      "Evidence Gaps & Raw Sections",
    ]) {
      if (!tabs.some((text) => text.includes(label))) {
        throw new Error(`service-report workbench tab missing: ${label}`);
      }
    }
    await page.waitForSelector("text=E2E ECS service declaration observed", { timeout: 10000 });
    if (contextRequests.length > 0) {
      throw new Error(
        `context tab fired ${contextRequests.length} request(s) while packet tab was active`,
      );
    }

    await page.getByRole("tab", { name: "Runtime Context & Infrastructure" }).click();
    await page.waitForSelector("text=checkout-service-svc", { timeout: 10000 });
    if (contextRequests.length === 0) {
      throw new Error("context tab issued no bounded context request after selection");
    }
    if (contextRequests.some((url) => url.includes("evidence_detail=handles"))) {
      return;
    }
    throw new Error("context request missed the evidence_detail=handles server bound");
  },
};
