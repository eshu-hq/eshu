// mockApiRelationships.ts — Playwright mock for the /relationships workbench
// endpoints (#12817):
//   - POST /api/v0/relationships/catalog (limit/offset paginated)
//   - POST /api/v0/relationships/edges (keyset cursor paginated)
// Delegates to the shared wire-faithful responder used by demoRouter.ts so both
// doubles honour Go's validation, unknown-field rejection, and paging contract.

import type { Route } from "playwright";
import { envelope } from "./mockApi.ts";
import {
  isRelationshipsWorkbenchPath,
  relationshipsWorkbenchResponse,
} from "../src/api/demoRelationshipsWorkbench.ts";

export async function handleRelationshipsRoute(
  route: Route,
  path: string,
  method: string,
): Promise<boolean> {
  if (method !== "POST" || !isRelationshipsWorkbenchPath(path)) return false;

  // postDataJSON() is synchronous in Playwright (returns null | Serializable,
  // not a Promise), so guard it with try/catch rather than `.catch()`.
  let body: unknown = null;
  const rawBody = route.request().postData();
  if (rawBody && rawBody.trim().length > 0) {
    try {
      body = route.request().postDataJSON();
    } catch (err) {
      const detail = err instanceof Error ? err.message : "malformed JSON";
      await route.fulfill({
        status: 400,
        contentType: "application/json",
        body: JSON.stringify({ error: "Bad Request", detail: `invalid JSON: ${detail}` }),
      });
      return true;
    }
  }

  const result = relationshipsWorkbenchResponse(path, body);
  if (result === null) return false;

  await route.fulfill({
    status: result.status,
    contentType: "application/json",
    body: JSON.stringify(
      result.status === 200
        ? envelope(result.data, result.capability)
        : { error: "Bad Request", detail: result.message },
    ),
  });
  return true;
}
