import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

// The lazy Topology tab renders the layered account graph for the mocked page.
export const pageTest: PageTest = {
  path: "/cloud?tab=topology",
  label: "Cloud - Topology",
  area: "cloud",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector(".cloud-topology .gcanvas-svg", { timeout: 10000 });
  },
};
