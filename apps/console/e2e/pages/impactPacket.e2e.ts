import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

// Deployable-unit packet tab (#12722): a packet deep link without ?tab= must
// open the packet tab and load the mocked GET packet through the real loader.
export const IMPACT_PACKET_SELECTORS = {
  activeTab: '[role="tab"][aria-selected="true"]:has-text("Deployable-unit packet")',
  packetId: "#impact-panel-packet >> text=investigation-evidence-packet:scope-demo:gen-demo-1",
} as const;

export const pageTest: PageTest = {
  path: "/impact?scope_id=scope-demo&generation_id=gen-demo-1",
  label: "Impact - Deployable-unit packet",
  area: "graph",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector(IMPACT_PACKET_SELECTORS.activeTab, { timeout: 10000 });
    await page.waitForSelector(IMPACT_PACKET_SELECTORS.packetId, { timeout: 10000 });
  },
};
