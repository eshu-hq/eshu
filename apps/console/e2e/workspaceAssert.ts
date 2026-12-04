// workspaceAssert.ts - Shared assertion for the /workspace/:kind/:id checks.

import type { Page } from "playwright";

// assertWorkspaceStory requires the loaded workspace page for entityName. The
// "Workspace unavailable" state renders no .workspace-page, so it fails here.
export async function assertWorkspaceStory(page: Page, entityName: string): Promise<void> {
  await page.waitForSelector(".workspace-page", { timeout: 10000 });
  await page
    .getByRole("heading", { level: 1, name: entityName, exact: true })
    .waitFor({ timeout: 10000 });
  await page
    .getByRole("heading", { name: "Deployment evidence map", exact: true })
    .waitFor({ timeout: 10000 });
}
