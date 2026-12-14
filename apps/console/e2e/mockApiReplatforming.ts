// mockApiReplatforming.ts — Playwright route adapter for the four Go
// replatforming routes (#12820):
//   - GET  /api/v0/replatforming/selectors
//   - POST /api/v0/replatforming/rollups
//   - POST /api/v0/replatforming/plans
//   - POST /api/v0/replatforming/ownership-packets
// Validation, paging, and truncation come from the shared Go-parity responder
// (src/api/demoReplatformingFixtures.ts). The mock dataset is larger than the
// default page (100) so the retained catalog workflow's Next-page step has a
// real second page to request.

import type { Route } from "playwright";

import { envelope } from "./mockApi.ts";
import { demoReplatformingFindings } from "../src/api/demoReplatformingData.ts";
import {
  replatformingWireResponse,
  type ReplatformingWireOutcome,
} from "../src/api/demoReplatformingFixtures.ts";

export const MOCK_REPLATFORMING_FINDINGS = demoReplatformingFindings(240);

/** The HTTP response the real Go handler would write for one request. */
export function buildReplatformingMockResponse(
  method: string,
  path: string,
  params: URLSearchParams,
  body: unknown,
): { readonly body: unknown; readonly status: number } | null {
  const outcome: ReplatformingWireOutcome | null = replatformingWireResponse(
    method,
    path,
    params,
    body,
    MOCK_REPLATFORMING_FINDINGS,
  );
  if (outcome === null) return null;
  if (outcome.ok) return { body: envelope(outcome.data, outcome.capability), status: 200 };
  if (outcome.shape === "plain") {
    // querycontract.WriteError: {"error": http.StatusText(status), "detail": message}.
    return { body: { detail: outcome.detail, error: "Bad Request" }, status: outcome.status };
  }
  return {
    body: envelope(null, outcome.capability, {
      capability: outcome.capability,
      code: outcome.code,
      message: outcome.detail,
    }),
    status: outcome.status,
  };
}

export async function handleReplatformingRoute(
  route: Route,
  path: string,
  method: string,
  params: URLSearchParams,
): Promise<boolean> {
  if (!path.startsWith("/api/v0/replatforming/")) return false;
  let body: unknown = null;
  if (method === "POST") {
    try {
      body = route.request().postDataJSON();
    } catch {
      body = null;
    }
  }
  const response = buildReplatformingMockResponse(method, path, params, body);
  if (response === null) return false;
  await route.fulfill({
    status: response.status,
    contentType: "application/json",
    body: JSON.stringify(response.body),
  });
  return true;
}
