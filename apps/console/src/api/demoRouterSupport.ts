// api/demoRouterSupport.ts
// Shared result adapters and path helpers for demoRouter.ts, split out
// (#12816) to keep the dispatch table under the file-size cap. Loaded only
// with demoRouter.ts itself, so it never lands in the eager console shell.
import type { DemoResult } from "./demoRouter";

// StatusDoubleResult is the status-tagged verdict the Go-faithful workbench
// doubles (repositories, entity resolve/context) return.
export type StatusDoubleResult =
  | { readonly status: 200; readonly capability: string; readonly data: unknown }
  | {
      readonly status: 400 | 404;
      readonly capability: string;
      readonly code: string;
      readonly message: string;
    };

// statusDoubleResult maps a status-tagged double onto a demo envelope result.
export function statusDoubleResult(result: StatusDoubleResult): DemoResult {
  return result.status === 200
    ? { capability: result.capability, data: result.data }
    : {
        capability: result.capability,
        data: null,
        error: { code: result.code, message: result.message },
      };
}

// NODES_WORKBENCH_PATH mirrors demoNodesWorkbench.isNodesWorkbenchPath so the
// router can decide without importing the responder module (#12818).
export const NODES_WORKBENCH_PATH = /^\/api\/v0\/(?:graph\/entities|entities\/[^/]+\/context)$/;

// ENTITY_CONTEXT_ROUTE mirrors demoEntityWorkbenchFixtures.ENTITY_CONTEXT_PATH
// (demoEntityWorkbenchFixtures.test pins them equal) so the router can decide
// without importing the fixture module.
export const ENTITY_CONTEXT_ROUTE = /^\/api\/v0\/entities\/([^/]+)\/context$/;

// entityWorkbenchDemoResponse answers the /explorer companion tabs (#12816):
// POST /api/v0/entities/resolve and GET /api/v0/entities/{entity_id}/context,
// from the same Go-faithful doubles the Playwright mocks serve. The fixture
// module loads only when one of these paths is hit.
export async function entityWorkbenchDemoResponse(
  path: string,
  method: string,
  params: URLSearchParams,
  body: unknown,
): Promise<DemoResult | null> {
  if (method === "POST" && path === "/api/v0/entities/resolve") {
    const { demoEntityResolve } = await import("./demoEntityWorkbenchFixtures");
    return statusDoubleResult(demoEntityResolve(body));
  }
  if (method === "GET" && path === "/api/v0/graph/entities") {
    const { nodesWorkbenchResponse } = await import("./demoNodesWorkbench");
    const result = nodesWorkbenchResponse(path, params);
    return result === null ? null : statusDoubleResult(result);
  }
  const context = method === "GET" ? ENTITY_CONTEXT_ROUTE.exec(path) : null;
  if (context === null) return null;
  const { demoEntityContext } = await import("./demoEntityWorkbenchFixtures");
  const entityResult = demoEntityContext(decodeURIComponent(context[1] ?? ""));
  if (entityResult.status === 200) return statusDoubleResult(entityResult);
  const { nodesWorkbenchResponse } = await import("./demoNodesWorkbench");
  const nodesResult = nodesWorkbenchResponse(path, params);
  return nodesResult === null ? statusDoubleResult(entityResult) : statusDoubleResult(nodesResult);
}

// workbenchTailDemoResponse answers /relationships (#12817), /replatforming (#12820),
// and /changed-since (#12821) tail routes from demoRouter.ts.
export async function workbenchTailDemoResponse(
  method: string,
  path: string,
  params: URLSearchParams,
  body: unknown,
): Promise<DemoResult | null> {
  if (
    method === "POST" &&
    (path === "/api/v0/relationships/catalog" || path === "/api/v0/relationships/edges")
  ) {
    const { demoRelationshipsResult } = await import("./demoRelationshipsWorkbench");
    const result = demoRelationshipsResult(path, body);
    return result === null ? null : invalidOr(result.capability, result);
  }
  if (path.startsWith("/api/v0/replatforming/")) {
    const { demoReplatformingResponse } = await import("./demoReplatformingFixtures");
    const result = demoReplatformingResponse(method, path, params, body);
    return result === null ? null : invalidOr(result.capability, result);
  }
  if (
    method === "GET" &&
    (path === "/api/v0/freshness/generations" ||
      path === "/api/v0/freshness/changed-since" ||
      path === "/api/v0/freshness/services/changed-since")
  ) {
    const { demoChangedSinceResponse } = await import("./demoChangedSinceFixtures");
    const result = demoChangedSinceResponse(path, params);
    if (result === null) return null;
    if (!result.ok) {
      return {
        capability: result.capability,
        data: null,
        error: {
          code: result.code,
          ...(result.details ? { details: result.details } : {}),
          message: result.detail,
        },
      };
    }
    return { capability: result.capability, data: result.data };
  }
  return null;
}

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
