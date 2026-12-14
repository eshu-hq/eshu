// api/demoFindingsFixtures.ts
// Thin dispatcher for the 4 paginated Go security findings & scanning alert
// demo fixtures (#12791). Implementation split across demoFindingsCloudHandler
// and demoFindingsScanningHandler to stay well below the 500-line file cap.

import { handleDemoCloudList, handleDemoCloudSummary } from "./demoFindingsCloudHandler";
import { handleDemoScanningAlerts } from "./demoFindingsScanningHandler";

const CLOUD_FINDINGS_PATH = "/api/v0/security/findings";
const CLOUD_FINDINGS_SUMMARY_PATH = "/api/v0/security/findings/summary";
const CODE_SCANNING_PATH = "/api/v0/supply-chain/code-scanning/alerts";
const SECRET_SCANNING_PATH = "/api/v0/supply-chain/secret-scanning/alerts";

export type DemoFindingsResult =
  | { readonly capability: string; readonly data: unknown; readonly ok: true }
  | { readonly capability: string; readonly detail: string; readonly ok: false };

export function demoFindingsResponse(
  path: string,
  params: URLSearchParams,
): DemoFindingsResult | null {
  if (path === CLOUD_FINDINGS_SUMMARY_PATH) return handleDemoCloudSummary(params);
  if (path === CLOUD_FINDINGS_PATH) return handleDemoCloudList(params);
  if (path === CODE_SCANNING_PATH) return handleDemoScanningAlerts(params, "code_scanning");
  if (path === SECRET_SCANNING_PATH) return handleDemoScanningAlerts(params, "secret_scanning");
  return null;
}
