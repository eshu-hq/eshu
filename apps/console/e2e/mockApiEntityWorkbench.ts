// mockApiEntityWorkbench.ts — Wire-faithful Playwright mocks for the /explorer
// workbench companion tabs (#12816):
//   - POST /api/v0/entities/resolve
//   - GET  /api/v0/entities/{entity_id}/context
// Both serve the same synthetic fixtures demo mode serves
// (src/api/demoEntityWorkbenchFixtures.ts). Success bodies use the envelope;
// 400/404 answers use Go's querycontract.WriteError plain shape
// ({"error": <status text>, "detail": <message>}) with the real status code.

import type { Route } from "playwright";
import { envelope } from "./mockApi.ts";
import {
  demoEntityContext,
  demoEntityResolve,
  ENTITY_CONTEXT_PATH,
  type EntityWorkbenchDoubleResult,
} from "../src/api/demoEntityWorkbenchFixtures.ts";

const STATUS_TEXT: Readonly<Record<number, string>> = { 400: "Bad Request", 404: "Not Found" };

export async function handleEntityWorkbenchRoute(
  route: Route,
  path: string,
  method: string,
): Promise<boolean> {
  if (method === "POST" && path === "/api/v0/entities/resolve") {
    let body: unknown = {};
    try {
      body = route.request().postDataJSON() ?? {};
    } catch {
      body = {};
    }
    await fulfill(route, demoEntityResolve(body));
    return true;
  }
  const context = method === "GET" ? ENTITY_CONTEXT_PATH.exec(path) : null;
  if (context !== null) {
    await fulfill(route, demoEntityContext(decodeURIComponent(context[1] ?? "")));
    return true;
  }
  return false;
}

async function fulfill(route: Route, result: EntityWorkbenchDoubleResult): Promise<void> {
  await route.fulfill({
    status: result.status,
    contentType: "application/json",
    body: JSON.stringify(
      result.status === 200
        ? envelope(result.data, result.capability)
        : { error: STATUS_TEXT[result.status] ?? "Error", detail: result.message },
    ),
  });
}
