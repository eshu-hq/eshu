// mockApiNodes.ts — Playwright mock for the /nodes workbench reads (#12818):
//   GET /api/v0/graph/entities           (kind counts + offset-paged list)
//   GET /api/v0/entities/{id}/context    (one node's context and provenance)
// Delegates to the same wire-faithful responder the demo router uses
// (src/api/demoNodesWorkbench.ts), so both doubles honour the Go paging
// contract, validation messages, last-page signals, and the 50-row
// relationship cap. Errors use Go's plain querycontract.WriteError body
// ({"error": http.StatusText(status), "detail": message}), as the real
// handlers do. Fixtures are synthetic.

import type { Route } from "playwright";
import { envelope } from "./mockApi.ts";
import { isNodesWorkbenchPath, nodesWorkbenchResponse } from "../src/api/demoNodesWorkbench.ts";

// GO_STATUS_TEXT covers the statuses the /nodes responder emits.
const GO_STATUS_TEXT: Readonly<Record<number, string>> = {
  400: "Bad Request",
  404: "Not Found",
};

/** Fulfills the /nodes workbench reads; returns false for anything else. */
export async function handleNodesRoute(
  route: Route,
  path: string,
  method: string,
  params: URLSearchParams,
): Promise<boolean> {
  if (method !== "GET" || !isNodesWorkbenchPath(path)) return false;
  const result = nodesWorkbenchResponse(path, params);
  if (result === null) return false;
  await route.fulfill({
    status: result.status,
    contentType: "application/json",
    body: JSON.stringify(
      result.status === 200
        ? envelope(result.data, result.capability)
        : { error: GO_STATUS_TEXT[result.status] ?? "Error", detail: result.message },
    ),
  });
  return true;
}
