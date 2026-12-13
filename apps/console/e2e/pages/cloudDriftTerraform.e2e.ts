import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

// Terraform tab must render config-vs-state findings from the shared demo
// model through the real loader (#12733): the six demo-prod findings, one
// outcome badge per outcome on the page (exact and derived), and an evidence
// inspector listing reducer atoms for the selected finding.
export const CLOUD_DRIFT_TERRAFORM_SELECTORS = {
  activeTab: '[role="tab"][aria-selected="true"]:has-text("Terraform config vs state")',
  atoms: '[role="region"][aria-label="Evidence atoms inspector"] .drift-atom',
  inspect: 'button:has-text("Inspect evidence")',
  inspector: '[role="region"][aria-label="Evidence atoms inspector"]',
  outcomeGroups: ".drift-outcome-groups > .badge",
  rows: ".drift-tf-row",
} as const;

export const pageTest: PageTest = {
  path: "/cloud-drift?tab=terraform&tf_scope_id=state_snapshot:s3:demo-prod",
  label: "Cloud Drift (Terraform config vs state)",
  area: "cloud",
  async assert(page: Page): Promise<void> {
    const s = CLOUD_DRIFT_TERRAFORM_SELECTORS;
    await page.waitForSelector(".page-shell", { timeout: 10000 });
    await page.waitForSelector(s.activeTab, { timeout: 10000 });
    await page.waitForSelector(s.rows, { timeout: 10000 });
    const rows = await page.locator(s.rows).count();
    if (rows < 6) throw new Error(`terraform drift tab rendered only ${rows} findings`);
    const outcomes = await page.locator(s.outcomeGroups).count();
    if (outcomes !== 2)
      throw new Error(`terraform drift tab rendered ${outcomes} outcome badges, want 2`);
    await page.locator(s.inspect).first().click();
    await page.waitForSelector(s.inspector, { timeout: 10000 });
    const atoms = await page.locator(s.atoms).count();
    if (atoms < 3) throw new Error(`evidence inspector listed only ${atoms} atoms`);
  },
};
