// mockApiExposure.ts — Playwright route adapter for the 4 Go exposure &
// attack-surface endpoints (#12795):
//   - GET /api/v0/security/compute-posture/summary
//   - GET /api/v0/security/compute-posture
//   - GET /api/v0/security/network/security-groups
//   - GET /api/v0/security/edge/cloudflare

import type { Route } from "playwright";
import { envelope } from "./mockApi.ts";
import {
  buildComputePostureListResponse,
  buildComputePostureSummaryResponse,
  type MockExposureResponse,
} from "./mockApiExposureCompute.ts";
import {
  buildCloudflareEdgeResponse,
  buildSecurityGroupsResponse,
} from "./mockApiExposurePerimeter.ts";

export {
  buildComputePostureListResponse,
  buildComputePostureSummaryResponse,
} from "./mockApiExposureCompute.ts";
export {
  buildCloudflareEdgeResponse,
  buildSecurityGroupsResponse,
} from "./mockApiExposurePerimeter.ts";

async function fulfillMock(route: Route, res: MockExposureResponse): Promise<boolean> {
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

export async function handleExposureRoute(
  route: Route,
  path: string,
  method: string,
  params: URLSearchParams,
): Promise<boolean> {
  if (method !== "GET") return false;
  if (path === "/api/v0/security/compute-posture/summary") {
    return fulfillMock(route, buildComputePostureSummaryResponse(params));
  }
  if (path === "/api/v0/security/compute-posture") {
    return fulfillMock(route, buildComputePostureListResponse(params));
  }
  if (path === "/api/v0/security/network/security-groups") {
    return fulfillMock(route, buildSecurityGroupsResponse(params));
  }
  if (path === "/api/v0/security/edge/cloudflare") {
    return fulfillMock(route, buildCloudflareEdgeResponse(params));
  }
  return false;
}
