// api/demoExposureFixtures.ts
// Unified demo-mode router for the 4 /exposure workbench routes (#12795):
//   - GET /api/v0/security/compute-posture/summary
//   - GET /api/v0/security/compute-posture
//   - GET /api/v0/security/network/security-groups
//   - GET /api/v0/security/edge/cloudflare

import { demoComputePostureList, demoComputePostureSummary } from "./demoExposureComputeHandler";
import {
  demoCloudflareEdgeResponse,
  demoSecurityGroupsResponse,
} from "./demoExposurePerimeterHandler";

export type DemoExposureResult =
  | { readonly ok: true; readonly capability: string; readonly data: Record<string, unknown> }
  | { readonly ok: false; readonly capability: string; readonly detail: string };

export function demoExposureResponse(
  path: string,
  params: URLSearchParams,
): DemoExposureResult | null {
  if (path === "/api/v0/security/compute-posture/summary") {
    const res = demoComputePostureSummary(params);
    return res.ok
      ? { capability: "security.compute_posture.summary", data: res.data, ok: true }
      : { capability: "security.compute_posture.summary", detail: res.detail, ok: false };
  }
  if (path === "/api/v0/security/compute-posture") {
    const res = demoComputePostureList(params);
    return res.ok
      ? { capability: "security.compute_posture.list", data: res.data, ok: true }
      : { capability: "security.compute_posture.list", detail: res.detail, ok: false };
  }
  if (path === "/api/v0/security/network/security-groups") {
    const res = demoSecurityGroupsResponse(params);
    return res.ok
      ? { capability: "security.network.security_groups", data: res.data, ok: true }
      : { capability: "security.network.security_groups", detail: res.detail, ok: false };
  }
  if (path === "/api/v0/security/edge/cloudflare") {
    const res = demoCloudflareEdgeResponse(params);
    return res.ok
      ? { capability: "security.edge.cloudflare", data: res.data, ok: true }
      : { capability: "security.edge.cloudflare", detail: res.detail, ok: false };
  }
  return null;
}
