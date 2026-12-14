// mockApiFindings.ts — Playwright route adapter for the 4 Go security findings
// & scanning alert endpoints (#12791):
//   - GET /api/v0/security/findings/summary
//   - GET /api/v0/security/findings
//   - GET /api/v0/supply-chain/code-scanning/alerts
//   - GET /api/v0/supply-chain/secret-scanning/alerts

import type { Route } from "playwright";
import { envelope } from "./mockApi.ts";
import {
  buildCloudFindingsListResponse,
  buildCloudFindingsSummaryResponse,
  type MockFindingsResponse,
} from "./mockApiFindingsCloud.ts";
import { buildScanningAlertsResponse } from "./mockApiFindingsScanning.ts";

export {
  buildCloudFindingsListResponse,
  buildCloudFindingsSummaryResponse,
} from "./mockApiFindingsCloud.ts";
export { buildScanningAlertsResponse } from "./mockApiFindingsScanning.ts";

async function fulfillMock(route: Route, res: MockFindingsResponse): Promise<boolean> {
  if (res.status === 400) {
    await route.fulfill({
      status: 400,
      contentType: "application/json",
      body: JSON.stringify(
        envelope(null, res.capability, { code: "INVALID_REQUEST", message: res.error }),
      ),
    });
    return true;
  }
  await route.fulfill({
    status: 200,
    contentType: "application/json",
    body: JSON.stringify(envelope(res.data, res.capability)),
  });
  return true;
}

export async function handleFindingsRoute(
  route: Route,
  path: string,
  method: string,
  params: URLSearchParams,
): Promise<boolean> {
  if (method !== "GET") return false;
  if (path === "/api/v0/security/findings/summary") {
    return fulfillMock(route, buildCloudFindingsSummaryResponse(params));
  }
  if (path === "/api/v0/security/findings") {
    return fulfillMock(route, buildCloudFindingsListResponse(params));
  }
  if (path === "/api/v0/supply-chain/code-scanning/alerts") {
    return fulfillMock(route, buildScanningAlertsResponse(params, "code_scanning"));
  }
  if (path === "/api/v0/supply-chain/secret-scanning/alerts") {
    return fulfillMock(route, buildScanningAlertsResponse(params, "secret_scanning"));
  }
  return false;
}
