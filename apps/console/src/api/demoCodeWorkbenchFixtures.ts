// api/demoCodeWorkbenchFixtures.ts
// Wire-faithful demo doubles for the /code-graph workbench routes (#12805).
// Validation messages copy the Go handlers exactly; all identifiers are
// synthetic demo values.

import { demoCodeFlow, demoSemanticHints } from "./demoCodeWorkbenchFlowFixtures";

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

export function demoCodeWorkbenchResponse(
  path: string,
  method: string,
  params: URLSearchParams,
  body: unknown,
): DemoCodeResult | null {
  if (!PATHS.has(path)) return null;
  const capability = CAPABILITY[path] ?? "code.workbench";
  if (path === "/api/v0/semantic/code-hints") {
    if (method !== "GET") return null;
    return demoSemanticHints(capability, params);
  }
  if (method !== "POST") return null;
  const b = rec(body);
  switch (path) {
    case "/api/v0/code/call-chain":
      return callChain(capability, b);
    case "/api/v0/code/call-chain/compare":
      return compare(capability, b);
    case "/api/v0/code/routes/callers":
      return routeCallers(capability, b);
    case "/api/v0/code/divergence/findings":
      return divergenceFindings(capability, b);
    case "/api/v0/code/divergence/report":
      return divergenceReport(capability, b);
    case "/api/v0/code/divergence/investigate":
      return divergenceInvestigate(capability, b);
    default:
      return demoCodeFlow(capability, path, b);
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
  if (s(b["start_entity_id"]) === "" && s(b["start"]) === "") {
    return invalid(capability, "start or start_entity_id is required");
  }
  if (s(b["end_entity_id"]) === "" && s(b["end"]) === "") {
    return invalid(capability, "end or end_entity_id is required");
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

const KIND_SHORT = ["exact", "renamed", "drifted", "wrapper_bypass", "convention_outlier"] as const;
const KIND_SET = new Set([
  "",
  ...KIND_SHORT,
  ...KIND_SHORT.map((k) => `parallel_implementation.${k}`),
]);

function findingRow(index: number, repoId: string) {
  const short = KIND_SHORT[index % KIND_SHORT.length] ?? "exact";
  const fingerprint = `fp-demo-${index + 1}`;
  return {
    finding_id: `finding:demo:${fingerprint}`,
    fingerprint,
    kind: `parallel_implementation.${short}`,
    members: [0, 1].map((m) => ({
      end_line: 30 + m * 10,
      entity_id: `content-entity:demo:dup-${index + 1}-${m + 1}`,
      entity_name: `duplicateHelper${index + 1}`,
      entity_type: "Function",
      file_path: `src/dup/helper${index + 1}_${m + 1}.ts`,
      language: "typescript",
      package: "src/dup",
      relative_path: `src/dup/helper${index + 1}_${m + 1}.ts`,
      repo_id: repoId,
      source_handle: {
        content_tool: "get_file_lines",
        drilldown_tool: "get_entity_context",
        end_line: 30 + m * 10,
        entity_id: `content-entity:demo:dup-${index + 1}-${m + 1}`,
        file_path: `src/dup/helper${index + 1}_${m + 1}.ts`,
        relative_path: `src/dup/helper${index + 1}_${m + 1}.ts`,
        repo_id: repoId,
        start_line: 5 + m * 10,
      },
      start_line: 5 + m * 10,
      token_count: 40,
    })),
    members_truncated: false,
    reasons: [{ code: "members_x_tokens", sentence: "2 members share 40 tokens.", value: 80 }],
    score: 80 - index,
    total_members: 2,
  };
}

function allFindings(repoId: string) {
  return Array.from({ length: 30 }, (_, i) => findingRow(i, repoId));
}

function divergenceFindings(capability: string, b: Record<string, unknown>): DemoCodeResult {
  if (s(b["repo_id"]) === "") return invalid(capability, "repo_id is required");
  const kind = s(b["kind"]);
  if (!KIND_SET.has(kind)) {
    return invalid(
      capability,
      'kind must be one of: "", "exact", "renamed", "drifted", "wrapper_bypass", "convention_outlier" (qualified "parallel_implementation.*" spellings accepted)',
    );
  }
  const limitRaw = n(b["limit"], 0);
  const offset = n(b["offset"], 0);
  if (limitRaw < 0) return invalid(capability, "limit must be >= 1");
  if (limitRaw > 100) return invalid(capability, "limit must be <= 100");
  if (offset < 0) return invalid(capability, "offset must be >= 0");
  if (offset > 10000) return invalid(capability, "offset must be <= 10000");
  const limit = limitRaw <= 0 ? 25 : limitRaw;
  const short = kind.replace("parallel_implementation.", "");
  const rows = allFindings(s(b["repo_id"])).filter(
    (row) => short === "" || row.kind === `parallel_implementation.${short}`,
  );
  const { page, truncated, next_offset } = slicePage(rows, limit, offset);
  return {
    capability,
    data: {
      count: page.length,
      findings: page,
      kind,
      limit,
      next_offset,
      offset,
      pagination: pageMeta(page.length, limit, offset, truncated),
      repo_id: s(b["repo_id"]),
      source_backend: "postgres_content_store",
      suppressions: { test_file: 1 },
      truncated,
    },
  };
}

function divergenceReport(capability: string, b: Record<string, unknown>): DemoCodeResult {
  if (s(b["repo_id"]) === "") return invalid(capability, "repo_id is required");
  const topRaw = n(b["top_per_kind"], 0);
  const limitRaw = n(b["limit"], 0);
  const offset = n(b["offset"], 0);
  if (topRaw < 0) return invalid(capability, "top_per_kind must be >= 0");
  if (topRaw > 10) return invalid(capability, "top_per_kind must be <= 10");
  if (limitRaw < 0) return invalid(capability, "limit must be >= 1");
  if (limitRaw > 10) return invalid(capability, "limit must be <= 10");
  if (limitRaw > 0 && topRaw > 0 && limitRaw !== topRaw) {
    return invalid(capability, "limit and top_per_kind must match when both are provided");
  }
  if (offset < 0) return invalid(capability, "offset must be >= 0");
  if (offset > 10000) return invalid(capability, "offset must be <= 10000");
  const topN = topRaw > 0 ? topRaw : limitRaw > 0 ? limitRaw : 3;
  const rows = allFindings(s(b["repo_id"]));
  const counts: Record<string, number> = {};
  const top: Record<string, unknown[]> = {};
  const truncated: Record<string, boolean> = {};
  for (const short of KIND_SHORT) {
    const qualified = `parallel_implementation.${short}`;
    const kindRows = rows.filter((row) => row.kind === qualified);
    counts[qualified] = kindRows.length;
    top[qualified] = kindRows.slice(offset, offset + topN);
    truncated[qualified] = offset + topN < kindRows.length;
  }
  const anyMore = Object.values(truncated).some(Boolean);
  return {
    capability,
    data: {
      counts,
      limit: topN,
      next_offset: anyMore ? offset + topN : null,
      offset,
      pagination: pageMeta(topN, topN, offset, anyMore),
      repo_id: s(b["repo_id"]),
      source_backend: "postgres_content_store",
      suppressions: { test_file: 1 },
      top,
      top_per_kind: topN,
      total: rows.length,
      truncated,
    },
  };
}

function divergenceInvestigate(capability: string, b: Record<string, unknown>): DemoCodeResult {
  if (s(b["repo_id"]) === "") return invalid(capability, "repo_id is required");
  const kind = s(b["kind"]);
  if (kind === "" || !KIND_SET.has(kind)) {
    return invalid(
      capability,
      'kind must be one of: "exact", "renamed", "drifted", "wrapper_bypass", "convention_outlier" (qualified "parallel_implementation.*" spellings accepted)',
    );
  }
  if (s(b["fingerprint"]) === "") return invalid(capability, "fingerprint is required");
  const short = kind.replace("parallel_implementation.", "");
  const found = allFindings(s(b["repo_id"])).find(
    (row) =>
      row.fingerprint === s(b["fingerprint"]) && row.kind === `parallel_implementation.${short}`,
  );
  if (!found) {
    return {
      capability,
      data: null,
      error: { code: "not_found", message: "divergence finding not found" },
    };
  }
  return {
    capability,
    data: {
      finding: found,
      next_steps: [
        {
          args: { end: "chargeCard", start: "handleCheckout" },
          purpose: "Trace member reachability.",
          tool: "call-chain",
        },
      ],
      repo_id: s(b["repo_id"]),
      suppressions: {},
      truncated: false,
    },
  };
}
