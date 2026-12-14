// api/demoRouterHelpers.ts
// Result builders and path parsers for the demo request dispatch table, split
// out of demoRouter.ts (#12820) to keep the router under the file-size cap.
// demoRouter.ts is the only importer, so both stay in the same async chunk.
import type { DemoResult } from "./demoRouter";

export function unsupported(capability: string, message: string): DemoResult {
  return {
    capability,
    data: null,
    error: {
      code: "demo_fixture_scope_not_covered",
      message,
    },
  };
}

// invalidOr maps a shared request model's verdict onto a demo result: a
// validation failure becomes an invalid_argument envelope error carrying the
// server-parity detail string.
export function invalidOr(
  capability: string,
  result:
    | { readonly ok: true; readonly data: unknown }
    | { readonly ok: false; readonly detail: string },
): DemoResult {
  if (!result.ok) {
    return { capability, data: null, error: { code: "invalid_argument", message: result.detail } };
  }
  return { capability, data: result.data };
}

export function numberParam(params: URLSearchParams, name: string, fallback: number): number {
  const value = Number(params.get(name));
  return Number.isFinite(value) && value > 0 ? value : fallback;
}

export function repoIdFromStatsPath(path: string): string {
  return decodeURIComponent(path.replace("/api/v0/repositories/", "").replace("/stats", ""));
}

export function repoNameFromStatsPath(path: string): string {
  return repoIdFromStatsPath(path).replace("repository:", "");
}

export function repoIdFromStoryPath(path: string): string {
  return decodeURIComponent(path.replace("/api/v0/repositories/", "").replace("/story", ""));
}

export function repoNameFromStoryPath(path: string): string {
  return repoIdFromStoryPath(path).replace("repository:", "");
}
