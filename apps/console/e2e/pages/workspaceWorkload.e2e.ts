import type { Page } from "playwright";
import type { PageTest } from "../types.ts";
import { assertWorkspaceStory } from "../workspaceAssert.ts";

export const pageTest: PageTest = {
  path: "/workspace/workloads/Deployment-checkout",
  label: "Workspace (workload)",
  area: "graph",
  async assert(page: Page): Promise<void> {
    await assertWorkspaceStory(page, "checkout-worker-service");
  },
};
