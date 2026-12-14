// mockApiCodeWorkbench.ts — Playwright doubles for the /code-graph
// workbench routes (#12805). Mirrors demoCodeWorkbenchFixtures wire shapes
// and Go-exact validation messages.

import type { Route } from "playwright";
import { envelope } from "./mockApi.ts";
import { mockCodeFlow, mockSemanticHints } from "./mockApiCodeWorkbenchFlow.ts";
import {
  mockDivergenceFindings,
  mockDivergenceInvestigate,
  mockDivergenceReport,
} from "./mockApiCodeWorkbenchDivergence.ts";

export type MockCodeResponse =
  | { readonly status: 200; readonly capability: string; readonly data: Record<string, unknown> }
  | { readonly status: 400 | 404; readonly capability: string; readonly error: string };

export interface DemoCodeResult {
  readonly capability: string;
  readonly data: unknown;
  readonly error?: { readonly code: string; readonly message: string };
}

const PATHS = new Set([
  "/api/v0/code/call-chain",
  "/api/v0/code/call-chain/compare",
  "/api/v0/code/routes/callers",
  "/api/v0/code/divergence/findings",
  "/api/v0/code/divergence/report",
  "/api/v0/code/divergence/investigate",
  "/api/v0/code/flow/cfg-summary",
  "/api/v0/code/flow/pdg-summary",
  "/api/v0/code/flow/reaching-def",
  "/api/v0/code/flow/taint-path",
  "/api/v0/semantic/code-hints",
]);

const CAPABILITY: Readonly<Record<string, string>> = {
  "/api/v0/code/call-chain": "call_graph.call_chain_path",
  "/api/v0/code/call-chain/compare": "call_graph.compare_code_paths",
  "/api/v0/code/divergence/findings": "code_divergence.findings",
  "/api/v0/code/divergence/investigate": "code_divergence.findings",
  "/api/v0/code/divergence/report": "code_divergence.findings",
  "/api/v0/code/flow/cfg-summary": "code_flow.cfg_summary",
  "/api/v0/code/flow/pdg-summary": "code_flow.pdg_summary",
  "/api/v0/code/flow/reaching-def": "code_flow.reaching_def",
  "/api/v0/code/flow/taint-path": "code_flow.taint_path",
  "/api/v0/code/routes/callers": "call_graph.route_to_caller",
  "/api/v0/semantic/code-hints": "semantic_evidence.code_hints.list",
};

function rec(body: unknown): Record<string, unknown> {
  return body !== null && typeof body === "object" && !Array.isArray(body)
    ? (body as Record<string, unknown>)
    : {};
}
function s(v: unknown): string {
  return typeof v === "string" ? v.trim() : "";
}
function n(v: unknown, fallback: number): number {
  return typeof v === "number" && Number.isFinite(v) ? Math.trunc(v) : fallback;
}
function invalid(capability: string, message: string): DemoCodeResult {
  return { capability, data: null, error: { code: "invalid_argument", message } };
}
function pageMeta(count: number, limit: number, offset: number, truncated: boolean) {
  return {
    count_basis: "lower_bound",
    has_more: truncated,
    limit,
    next_args: truncated ? { offset: offset + count } : null,
    offset,
    returned: count,
    truncated,
  };
}
function slicePage<T>(rows: readonly T[], limit: number, offset: number) {
  const page = rows.slice(offset, offset + limit);
  const truncated = offset + page.length < rows.length;
  return {
    next_offset: truncated && page.length > 0 ? offset + page.length : null,
    page,
    truncated,
  };
}

const FLOW_FIELDS = new Set([
  "file_path",
  "language",
  "limit",
  "line",
  "offset",
  "repo_id",
  "symbol",
]);
const CHAIN_FIELDS = [
  "cross_repo",
  "end",
  "end_entity_id",
  "end_repo_id",
  "limit",
  "max_depth",
  "offset",
  "repo_id",
  "start",
  "start_entity_id",
  "start_repo_id",
] as const;

const REQUEST_FIELDS: Readonly<Record<string, ReadonlySet<string>>> = {
  "/api/v0/code/call-chain": new Set(CHAIN_FIELDS),
  "/api/v0/code/call-chain/compare": new Set([...CHAIN_FIELDS, "max_paths"]),
  "/api/v0/code/divergence/findings": new Set([
    "include_tests",
    "kind",
    "limit",
    "offset",
    "repo_id",
  ]),
  "/api/v0/code/divergence/investigate": new Set([
    "fingerprint",
    "include_tests",
    "kind",
    "repo_id",
  ]),
  "/api/v0/code/divergence/report": new Set([
    "include_tests",
    "limit",
    "offset",
    "repo_id",
    "top_per_kind",
  ]),
  "/api/v0/code/flow/cfg-summary": FLOW_FIELDS,
  "/api/v0/code/flow/pdg-summary": FLOW_FIELDS,
  "/api/v0/code/flow/reaching-def": FLOW_FIELDS,
  "/api/v0/code/flow/taint-path": FLOW_FIELDS,
  "/api/v0/code/routes/callers": new Set([
    "limit",
    "max_depth",
    "method",
    "offset",
    "path",
    "repo_id",
    "service_id",
    "service_name",
  ]),
};

const POSITIVE_LIMIT_PATHS = new Set([
  "/api/v0/code/call-chain/compare",
  "/api/v0/code/divergence/findings",
  "/api/v0/code/divergence/report",
]);

function strictDecodeError(
  capability: string,
  path: string,
  b: Record<string, unknown>,
): DemoCodeResult | null {
  const allowed = REQUEST_FIELDS[path];
  const unknownField = Object.keys(b).find((key) => allowed !== undefined && !allowed.has(key));
  if (unknownField !== undefined) {
    return invalid(capability, `invalid JSON: json: unknown field "${unknownField}"`);
  }
  if (
    POSITIVE_LIMIT_PATHS.has(path) &&
    Object.prototype.hasOwnProperty.call(b, "limit") &&
    b["limit"] !== null &&
    b["limit"] !== undefined
  ) {
    const explicitLimit = n(b["limit"], 0);
    if (explicitLimit < 1) return invalid(capability, "limit must be >= 1");
  }
  return null;
}

function demoCodeWorkbenchResponse(
  path: string,
  method: string,
  params: URLSearchParams,
  body: unknown,
): DemoCodeResult | null {
  if (!PATHS.has(path)) return null;
  const capability = CAPABILITY[path] ?? "code.workbench";
  if (path === "/api/v0/semantic/code-hints") {
    if (method !== "GET") return null;
    return mockSemanticHints(capability, params);
  }
  if (method !== "POST") return null;
  const b = rec(body);
  const decodeErr = strictDecodeError(capability, path, b);
  if (decodeErr !== null) return decodeErr;
  switch (path) {
    case "/api/v0/code/call-chain":
      return callChain(capability, b);
    case "/api/v0/code/call-chain/compare":
      return compare(capability, b);
    case "/api/v0/code/routes/callers":
      return routeCallers(capability, b);
    case "/api/v0/code/divergence/findings":
      return mockDivergenceFindings(capability, b);
    case "/api/v0/code/divergence/report":
      return mockDivergenceReport(capability, b);
    case "/api/v0/code/divergence/investigate":
      return mockDivergenceInvestigate(capability, b);
    default:
      return mockCodeFlow(capability, path, b);
  }
}

function node(id: string, name: string) {
  return { id, name };
}

function callChain(capability: string, b: Record<string, unknown>): DemoCodeResult {
  if (s(b["start_entity_id"]) === "" && s(b["start"]) === "") {
    return invalid(capability, "start or start_entity_id is required");
  }
  if (s(b["end_entity_id"]) === "" && s(b["end"]) === "") {
    return invalid(capability, "end or end_entity_id is required");
  }
  const limitRaw = n(b["limit"], 0);
  const offset = n(b["offset"], 0);
  const cross = b["cross_repo"] === true;
  if (limitRaw < 0) return invalid(capability, "limit must be >= 0");
  if (offset < 0) return invalid(capability, "offset must be >= 0");
  if (offset > 1000) return invalid(capability, "offset must be <= 1000");
  if (!cross && (s(b["start_repo_id"]) !== "" || s(b["end_repo_id"]) !== "")) {
    return invalid(capability, "start_repo_id and end_repo_id require cross_repo");
  }
  if (cross && s(b["start_repo_id"]) === "" && s(b["repo_id"]) === "") {
    return invalid(capability, "cross_repo call-chain traversal requires start_repo_id or repo_id");
  }
  if (cross && s(b["end_repo_id"]) === "" && s(b["repo_id"]) === "") {
    return invalid(capability, "cross_repo call-chain traversal requires end_repo_id or repo_id");
  }
  const limit = limitRaw <= 0 ? 5 : Math.min(limitRaw, 50);
  const startName = s(b["start"]) || "handleCheckout";
  const endName = s(b["end"]) || "chargeCard";
  const rows = Array.from({ length: 12 }, (_, i) => ({
    chain: [
      node(`content-entity:demo:${startName}`, startName),
      node(`content-entity:demo:step${i + 1}`, `step${i + 1}`),
      node(`content-entity:demo:${endName}`, endName),
    ],
    depth: 2,
  }));
  const { page, truncated, next_offset } = slicePage(rows, limit, offset);
  return {
    capability,
    data: {
      chains: page,
      count: page.length,
      cross_repo: cross,
      end: s(b["end"]),
      end_entity_id: s(b["end_entity_id"]),
      end_repo_id: s(b["end_repo_id"]),
      limit,
      next_offset,
      offset,
      pagination: pageMeta(page.length, limit, offset, truncated),
      repo_id: s(b["repo_id"]),
      start: s(b["start"]),
      start_entity_id: s(b["start_entity_id"]),
      start_repo_id: s(b["start_repo_id"]),
      truncated,
    },
  };
}

function compare(capability: string, b: Record<string, unknown>): DemoCodeResult {
  if (s(b["repo_id"]) === "") return invalid(capability, "repo_id is required");
  if (b["cross_repo"] === true) {
    return invalid(
      capability,
      "cross_repo compare is not supported; scope both entities to repo_id",
    );
  }
  const limitRaw = n(b["limit"], 0);
  const maxPathsRaw = n(b["max_paths"], 0);
  const offset = n(b["offset"], 0);
  if (limitRaw < 0 || limitRaw > 20) return invalid(capability, "limit must be between 1 and 20");
  if (maxPathsRaw < 0) return invalid(capability, "max_paths must be >= 1");
  if (limitRaw > 0 && maxPathsRaw > 0 && limitRaw !== maxPathsRaw) {
    return invalid(capability, "limit and max_paths must match when both are provided");
  }
  if (offset < 0) return invalid(capability, "offset must be >= 0");
  if (offset > 1000) return invalid(capability, "offset must be <= 1000");
  if (s(b["start_repo_id"]) !== "" || s(b["end_repo_id"]) !== "") {
    return invalid(capability, "start_repo_id and end_repo_id require cross_repo");
  }
  if (
    (s(b["start_entity_id"]) === "" && s(b["start"]) === "") ||
    (s(b["end_entity_id"]) === "" && s(b["end"]) === "")
  ) {
    return {
      capability,
      data: null,
      error: {
        code: "not_found",
        message: `call chain endpoint not found: "${s(b["start"])}" to "${s(b["end"])}" in repository "${s(b["repo_id"])}"`,
      },
    };
  }
  const maxPaths = maxPathsRaw > 0 ? maxPathsRaw : limitRaw > 0 ? limitRaw : 5;
  const startName = s(b["start"]) || "handleCheckout";
  const endName = s(b["end"]) || "chargeCard";
  const rows = Array.from({ length: 8 }, (_, i) => ({
    confidence: 0.9 - i * 0.05,
    depth: 2,
    nodes: [
      node(`content-entity:demo:${startName}`, startName),
      node(`content-entity:demo:alt${i + 1}`, `alt${i + 1}`),
      node(`content-entity:demo:${endName}`, endName),
    ],
  }));
  const { page, truncated, next_offset } = slicePage(rows, maxPaths, offset);
  return {
    capability,
    data: {
      end: s(b["end"]),
      end_entity_id: s(b["end_entity_id"]),
      limit: maxPaths,
      max_depth: n(b["max_depth"], 4) <= 0 ? 4 : Math.min(n(b["max_depth"], 4), 6),
      max_paths: maxPaths,
      next_offset,
      offset,
      pagination: pageMeta(page.length, maxPaths, offset, truncated),
      paths: page,
      repo_id: s(b["repo_id"]),
      source_backend: "graph",
      start: s(b["start"]),
      start_entity_id: s(b["start_entity_id"]),
      truncated,
      visited: 42,
    },
  };
}

function routeCallers(capability: string, b: Record<string, unknown>): DemoCodeResult {
  const offset = n(b["offset"], 0);
  if (offset < 0) return invalid(capability, "offset must be >= 0");
  if (offset > 10000) return invalid(capability, "offset must be <= 10000");
  if (s(b["path"]) === "") return invalid(capability, "path is required");
  if (s(b["repo_id"]) === "" && s(b["service_id"]) === "" && s(b["service_name"]) === "") {
    return invalid(capability, "repo_id, service_id, or service_name is required");
  }
  const limitRaw = n(b["limit"], 0);
  const limit = limitRaw <= 0 ? 25 : Math.min(limitRaw, 100);
  const repoId = s(b["repo_id"]) || "repository:checkout-service";
  const combined = Array.from({ length: 30 }, (_, i) => ({
    depth: 1,
    direction: i % 2 === 0 ? "incoming" : "outgoing",
    end_line: 40 + i,
    entity_id: `content-entity:demo:route-peer-${i + 1}`,
    file_path: `src/routes/peer${i + 1}.ts`,
    language: "typescript",
    name: `routePeer${i + 1}`,
    repo_id: repoId,
    start_line: 10 + i,
  }));
  const { page, truncated, next_offset } = slicePage(combined, limit, offset);
  const strip = (rows: typeof combined) => rows.map(({ direction: _d, ...rest }) => rest);
  return {
    capability,
    data: {
      callees: strip(page.filter((r) => r.direction !== "incoming")),
      callers: strip(page.filter((r) => r.direction === "incoming")),
      handler: {
        end_line: 32,
        entity_id: "content-entity:demo:checkout-handler",
        file_path: "src/routes/checkout.ts",
        language: "typescript",
        name: "checkoutHandler",
        repo_id: repoId,
        start_line: 12,
        truth_edge: "HANDLES_ROUTE",
        truth_level: "exact",
      },
      impact: { repositories: [], workloads: [] },
      limit,
      max_depth: n(b["max_depth"], 2) <= 0 ? 2 : Math.min(n(b["max_depth"], 2), 5),
      next_offset,
      offset,
      pagination: pageMeta(page.length, limit, offset, truncated),
      partial: truncated,
      route: {
        endpoint_id: "endpoint:demo:checkout",
        framework: "express",
        method: s(b["method"]).toUpperCase() || "POST",
        path: s(b["path"]),
        repo_id: repoId,
      },
      status: "complete",
      truncated,
      truth_source: "HANDLES_ROUTE",
    },
  };
}

export function buildCodeWorkbenchResponse(
  path: string,
  method: string,
  params: URLSearchParams,
  body: unknown,
): MockCodeResponse | null {
  const result = demoCodeWorkbenchResponse(path, method, params, body);
  if (result === null) return null;
  if (result.error) {
    return {
      capability: result.capability,
      error: result.error.message,
      status: result.error.code === "not_found" ? 404 : 400,
    };
  }
  return {
    capability: result.capability,
    data: result.data as Record<string, unknown>,
    status: 200,
  };
}

export async function handleCodeWorkbenchRoute(
  route: Route,
  path: string,
  method: string,
  params: URLSearchParams,
): Promise<boolean> {
  let body: unknown = null;
  if (method === "POST") {
    try {
      body = route.request().postDataJSON() as unknown;
    } catch {
      body = null;
    }
  }
  const res = buildCodeWorkbenchResponse(path, method, params, body);
  if (res === null) return false;
  if (res.status !== 200) {
    await route.fulfill({
      status: res.status,
      contentType: "application/json",
      body: JSON.stringify(
        envelope(null, res.capability, {
          code: res.status === 404 ? "not_found" : "invalid_argument",
          message: res.error,
        }),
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
