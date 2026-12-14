// mockApiChangedSince.ts — Wire-faithful Playwright mock handlers for the
// 3-tab /changed-since workbench (#12821), delegating to the shared Go-exact
// fixture builders in src/api/demoChangedSinceFixtures.ts.

import type { Route } from "playwright";
import { envelope } from "./mockApi.ts";
import {
  buildDemoGenerationLifecycleResponse,
  buildDemoRepositoryChangedSinceResponse,
  buildDemoServiceChangedSinceResponse,
  type ChangedSinceFixtureVerdict,
} from "../src/api/demoChangedSinceFixtures.ts";

export {
  buildDemoGenerationLifecycleResponse as buildGenerationLifecycleMockResponse,
  buildDemoRepositoryChangedSinceResponse as buildRepositoryChangedSinceMockResponse,
  buildDemoServiceChangedSinceResponse as buildServiceChangedSinceMockResponse,
};

export async function handleChangedSinceRoute(
  route: Route,
  path: string,
  method: string,
  params: URLSearchParams,
): Promise<boolean> {
  if (method !== "GET") return false;

  let verdict: ChangedSinceFixtureVerdict | null = null;
  if (path === "/api/v0/freshness/generations") {
    verdict = buildDemoGenerationLifecycleResponse(params);
  } else if (path === "/api/v0/freshness/changed-since") {
    verdict = buildDemoRepositoryChangedSinceResponse(params);
  } else if (path === "/api/v0/freshness/services/changed-since") {
    verdict = buildDemoServiceChangedSinceResponse(params);
  }
  if (verdict === null) return false;

  if (!verdict.ok) {
    if (verdict.status === 400) {
      await route.fulfill({
        body: JSON.stringify({ detail: verdict.detail, error: "Bad Request" }),
        contentType: "application/json",
        status: 400,
      });
      return true;
    }
    await route.fulfill({
      body: JSON.stringify({
        data: null,
        error: {
          code: verdict.code,
          ...(verdict.details ? { details: verdict.details } : {}),
          message: verdict.detail,
        },
        truth: null,
      }),
      contentType: "application/json",
      status: verdict.status,
    });
    return true;
  }

  await route.fulfill({
    body: JSON.stringify(envelope(verdict.data, verdict.capability)),
    contentType: "application/json",
    status: 200,
  });
  return true;
}
