import type { Page } from "playwright";
import type { PageTest } from "../types.ts";
import { assertWorkspaceStory } from "../workspaceAssert.ts";

export const pageTest: PageTest = {
  path: "/workspace/repositories/checkout-source",
  label: "Workspace (repository)",
  area: "graph",
  async assert(page: Page): Promise<void> {
    await assertWorkspaceStory(page, "checkout-source-repo");
  },
};
