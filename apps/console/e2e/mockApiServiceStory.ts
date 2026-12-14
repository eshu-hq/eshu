// mockApiServiceStory.ts — Wire-faithful Playwright mocks for the /service-story
// workbench (#12802):
//   - GET  /api/v0/services/{name}/story
//   - POST /api/v0/visualizations/derive
// The Context tab's GET /api/v0/services/{name}/context is served by
// mockApiPages.ts (shared with the /exposure ingress tab). All three read the
// same synthetic fixtures the demo router serves, so the two stay in step.

import type { Route } from "playwright";
import { envelope } from "./mockApi.ts";
import { demoServiceDerive, demoServiceStory } from "../src/api/demoServiceStoryFixtures.ts";

const SERVICE_STORY_PATH = /^\/api\/v0\/services\/([^/]+)\/story$/;

export async function handleServiceStoryRoute(
  route: Route,
  path: string,
  method: string,
): Promise<boolean> {
  const story = method === "GET" ? SERVICE_STORY_PATH.exec(path) : null;
  if (story !== null) {
    const result = demoServiceStory(decodeURIComponent(story[1] ?? ""));
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(envelope(result.data, result.capability)),
    });
    return true;
  }
  if (method === "POST" && path === "/api/v0/visualizations/derive") {
    let body: unknown = {};
    try {
      body = route.request().postDataJSON() ?? {};
    } catch {
      body = {};
    }
    const result = demoServiceDerive(body);
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(envelope(result.data, result.capability)),
    });
    return true;
  }
  return false;
}
