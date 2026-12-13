// mockApiCicd.ts — Playwright mock handlers for the 3-tab CI/CD workbench:
//   - GET /api/v0/ci-cd/run-correlations/count
//   - GET /api/v0/ci-cd/run-correlations/inventory
//   - GET /api/v0/ci-cd/run-correlations
//   - GET /api/v0/ci-cd/runs
//   - GET /api/v0/ci-cd/deployments
//
// Mirrors go/internal/query/cicd/{handler,run_correlation_aggregates_handler,runs_handler}.go
// including Go's plain WriteError 400 shape ({"error":"Bad Request","detail":...}),
// check ordering, and route-specific validation rules.

import type { Route } from "playwright";
import { envelope } from "./mockApi.ts";
import {
  MOCK_CICD_CORRELATIONS,
  MOCK_CICD_DEPLOYMENTS,
  MOCK_CICD_RUNS,
  type MockCorrelationRow,
} from "./mockApiCicdFixtures.ts";

export { MOCK_CICD_CORRELATIONS, MOCK_CICD_DEPLOYMENTS, MOCK_CICD_RUNS };
export type { MockCorrelationRow };

const VALID_OUTCOMES = new Set(["exact", "derived", "ambiguous", "unresolved", "rejected"]);
const VALID_GROUP_BY = new Set(["outcome", "environment", "repository_id", "provider"]);

export interface CicdMockResult {
  readonly body: Record<string, unknown>;
  readonly status: number;
}

export function cicdMockResponse(
  path: string,
  method: string,
  params: URLSearchParams,
): CicdMockResult | null {
  if (method !== "GET") return null;
  if (path === "/api/v0/ci-cd/run-correlations/count") return countResponse(params);
  if (path === "/api/v0/ci-cd/run-correlations/inventory") return inventoryResponse(params);
  if (path === "/api/v0/ci-cd/run-correlations") return listCorrelationsResponse(params);
  if (path === "/api/v0/ci-cd/runs") return listRunsResponse(params);
  if (path === "/api/v0/ci-cd/deployments") return listDeploymentsResponse(params);
  return null;
}

export async function handleCicdRoute(
  route: Route,
  path: string,
  method: string,
  params: URLSearchParams,
): Promise<boolean> {
  const result = cicdMockResponse(path, method, params);
  if (result === null) return false;
  await route.fulfill({
    status: result.status,
    contentType: "application/json",
    body: JSON.stringify(result.body),
  });
  return true;
}

function ok(data: unknown, capability: string): CicdMockResult {
  return { status: 200, body: envelope(data, capability) as unknown as Record<string, unknown> };
}

// Mirrors go/internal/query/querycontract/http.go WriteError.
function badRequest(detail: string): CicdMockResult {
  return { status: 400, body: { detail, error: "Bad Request" } };
}

function validateOutcome(params: URLSearchParams): string | null {
  const outcome = param(params, "outcome");
  if (outcome !== "" && !VALID_OUTCOMES.has(outcome)) {
    return "outcome must be one of exact, derived, ambiguous, unresolved, rejected";
  }
  return null;
}

function parseRangeLimit(raw: string, max: number): number | string {
  if (!/^-?\d+$/.test(raw)) return `limit must be between 1 and ${max}`;
  const parsed = Number(raw);
  if (!Number.isSafeInteger(parsed) || parsed <= 0 || parsed > max) {
    return `limit must be between 1 and ${max}`;
  }
  return parsed;
}

function parseInventoryLimit(raw: string): number | string {
  if (raw === "") return 100;
  if (!/^-?\d+$/.test(raw)) return "limit must be a positive integer";
  const parsed = Number(raw);
  if (!Number.isSafeInteger(parsed) || parsed < 1) return "limit must be a positive integer";
  if (parsed > 500) return "limit exceeds maximum";
  return parsed;
}

function parseInventoryOffset(raw: string): number | string {
  if (raw === "") return 0;
  if (!/^-?\d+$/.test(raw)) return "offset must be a non-negative integer";
  const parsed = Number(raw);
  if (!Number.isSafeInteger(parsed) || parsed < 0) return "offset must be a non-negative integer";
  if (parsed > 10000) return "offset exceeds maximum";
  return parsed;
}

function filterCorrelations(params: URLSearchParams): readonly MockCorrelationRow[] {
  const runId = param(params, "provider_run_id") || param(params, "run_id");
  return MOCK_CICD_CORRELATIONS.filter(
    (row) =>
      matchEq(param(params, "scope_id"), row.scope_id) &&
      matchEq(param(params, "repository_id"), row.repository_id) &&
      matchEq(param(params, "commit_sha"), row.commit_sha) &&
      matchEq(param(params, "provider"), row.provider) &&
      matchEq(runId, row.run_id) &&
      matchEq(param(params, "artifact_digest"), row.artifact_digest) &&
      matchEq(param(params, "image_ref"), row.image_ref) &&
      matchEq(param(params, "environment"), row.environment) &&
      matchEq(param(params, "outcome"), row.outcome),
  );
}

function aggregateScope(params: URLSearchParams): Record<string, string> {
  const scope: Record<string, string> = {};
  for (const key of [
    "scope_id",
    "repository_id",
    "commit_sha",
    "provider",
    "artifact_digest",
    "image_ref",
    "environment",
    "outcome",
  ]) {
    const val = param(params, key);
    if (val !== "") scope[key] = val;
  }
  return scope;
}

function countResponse(params: URLSearchParams): CicdMockResult {
  const err = validateOutcome(params);
  if (err !== null) return badRequest(err);
  const rows = filterCorrelations(params);
  const byOutcome: Record<string, number> = {};
  const byEnvironment: Record<string, number> = {};
  const byProvider: Record<string, number> = {};
  for (const row of rows) {
    const o = row.outcome || "unknown";
    const e = row.environment || "unknown";
    const p = row.provider || "unknown";
    byOutcome[o] = (byOutcome[o] ?? 0) + 1;
    byEnvironment[e] = (byEnvironment[e] ?? 0) + 1;
    byProvider[p] = (byProvider[p] ?? 0) + 1;
  }
  return ok(
    {
      by_environment: byEnvironment,
      by_outcome: byOutcome,
      by_provider: byProvider,
      scope: aggregateScope(params),
      total_correlations: rows.length,
    },
    "ci_cd.run_correlations.aggregate",
  );
}

function inventoryResponse(params: URLSearchParams): CicdMockResult {
  // Match Go check order in run_correlation_aggregates_handler.go:
  // group_by -> limit -> offset -> outcome.
  const groupBy = param(params, "group_by") || "outcome";
  if (!VALID_GROUP_BY.has(groupBy)) {
    return badRequest("group_by must be one of outcome, environment, repository_id, provider");
  }
  const limit = parseInventoryLimit(param(params, "limit"));
  if (typeof limit === "string") return badRequest(limit);
  const offset = parseInventoryOffset(param(params, "offset"));
  if (typeof offset === "string") return badRequest(offset);
  const outcomeErr = validateOutcome(params);
  if (outcomeErr !== null) return badRequest(outcomeErr);

  const rows = filterCorrelations(params);
  const counts = new Map<string, number>();
  for (const row of rows) {
    const key =
      (groupBy === "outcome"
        ? row.outcome
        : groupBy === "environment"
          ? row.environment
          : groupBy === "provider"
            ? row.provider
            : row.repository_id) || "unknown";
    counts.set(key, (counts.get(key) ?? 0) + 1);
  }
  const sorted = [...counts.entries()]
    .map(([value, count]) => ({ count, dimension: groupBy, value }))
    .sort((a, b) => b.count - a.count || a.value.localeCompare(b.value));
  const buckets = sorted.slice(offset, offset + limit);
  const truncated = offset + limit < sorted.length;
  const nextOffset = truncated && offset + limit <= 10000 ? offset + limit : null;
  return ok(
    {
      buckets,
      count: buckets.length,
      group_by: groupBy,
      limit,
      next_offset: nextOffset,
      offset,
      scope: aggregateScope(params),
      truncated,
    },
    "ci_cd.run_correlations.aggregate",
  );
}

function listCorrelationsResponse(params: URLSearchParams): CicdMockResult {
  const rawLimit = param(params, "limit");
  if (rawLimit === "") return badRequest("limit is required");
  const limit = parseRangeLimit(rawLimit, 200);
  if (typeof limit === "string") return badRequest(limit);

  // Note: Go's listRunCorrelations does NOT reject unknown outcome values;
  // they simply match 0 rows and return 200.
  const runId = param(params, "provider_run_id") || param(params, "run_id");
  const hasDisambiguator =
    param(params, "scope_id") !== "" ||
    param(params, "repository_id") !== "" ||
    param(params, "commit_sha") !== "" ||
    param(params, "artifact_digest") !== "" ||
    param(params, "image_ref") !== "" ||
    param(params, "environment") !== "";
  if (!hasDisambiguator && runId === "") {
    return badRequest(
      "scope_id, repository_id, commit_sha, provider_run_id, artifact_digest, image_ref, or environment is required",
    );
  }
  if (runId !== "" && param(params, "provider") === "" && !hasDisambiguator) {
    return badRequest("provider is required when provider_run_id is the only anchor");
  }

  const afterId = param(params, "after_correlation_id");
  const filtered = filterCorrelations(params).filter(
    (row) => afterId === "" || row.correlation_id > afterId,
  );
  const page = filtered.slice(0, limit);
  const truncated = filtered.length > limit;
  const last = page[page.length - 1];
  const digestCount = page.filter((r) => r.artifact_digest !== "").length;
  const imageCount = page.filter((r) => r.image_ref !== "").length;
  const ambiguousCount = page.filter((r) => r.outcome === "ambiguous").length;

  return ok(
    {
      collector_readiness: {
        collector_kind: "ci_cd_run",
        counts: { results_returned: page.length, results_truncated: truncated },
        readiness_state: page.length > 0 ? "ready_with_results" : "ready_zero_results",
      },
      correlations: page.map(({ scope_id: _scope, ...wireRow }) => wireRow),
      count: page.length,
      evidence_summary: {
        live_run_correlations: {
          count: page.length,
          reason: page.length > 0 ? "live correlation rows observed" : "no matching rows",
          state: page.length > 0 ? "present" : "missing",
          truncated,
        },
        missing_evidence: digestCount === 0 ? ["ci_run_to_image_artifact_evidence_missing"] : [],
        reason: "Mock CI/CD evidence summary mirrors Go repositoryartifacts builder.",
        run_artifact_evidence: {
          ambiguous_count: ambiguousCount,
          artifact_digest_count: digestCount,
          count: page.length,
          image_ref_count: imageCount,
          reason: digestCount > 0 ? "artifact digest observed" : "no digest evidence",
          state: ambiguousCount > 0 ? "ambiguous" : digestCount > 0 ? "present" : "missing",
          truncated: false,
        },
        static_workflow_artifacts: {
          ambiguous_count: 0,
          count: 2,
          evidence_class: "workflow_image_ref",
          image_ref_count: 2,
          paths: [".github/workflows/deploy.yml", ".github/workflows/release.yml"],
          reason: "workflow definitions reference OCI images",
          state: "present",
          truncated: false,
          unresolved_count: 0,
        },
      },
      limit,
      ...(truncated && last ? { next_cursor: { after_correlation_id: last.correlation_id } } : {}),
      truncated,
    },
    "ci_cd.run_correlations.list",
  );
}

function listRunsResponse(params: URLSearchParams): CicdMockResult {
  const rawLimit = param(params, "limit");
  const limit = rawLimit === "" ? 50 : parseRangeLimit(rawLimit, 200);
  if (typeof limit === "string") return badRequest(limit);
  const offset = decodeOpaqueCursor(param(params, "cursor"));
  if (offset === null) {
    return badRequest(
      "cursor is invalid or does not match query filters; restart paging without it",
    );
  }
  const filtered = MOCK_CICD_RUNS.filter(
    (row) =>
      matchEq(param(params, "repository_id"), row.repository_id) &&
      matchEq(param(params, "workflow_name"), row.workflow_name) &&
      matchEq(param(params, "commit_sha"), row.commit_sha) &&
      matchEq(param(params, "branch"), row.branch) &&
      matchEq(param(params, "environment"), row.environment) &&
      matchEq(param(params, "status"), row.status) &&
      matchEq(param(params, "provider"), row.provider) &&
      matchEq(param(params, "scope_id"), row.scope_id),
  );
  const page = filtered.slice(offset, offset + limit);
  const truncated = offset + limit < filtered.length;
  return ok(
    {
      count: page.length,
      limit,
      ...(truncated ? { next_cursor: encodeOpaqueCursor(offset + limit) } : {}),
      runs: page,
      truncated,
    },
    "ci_cd.runs.list",
  );
}

function listDeploymentsResponse(params: URLSearchParams): CicdMockResult {
  const rawLimit = param(params, "limit");
  const limit = rawLimit === "" ? 50 : parseRangeLimit(rawLimit, 200);
  if (typeof limit === "string") return badRequest(limit);
  const offset = decodeOpaqueCursor(param(params, "cursor"));
  if (offset === null) {
    return badRequest(
      "cursor is invalid or does not match query filters; restart paging without it",
    );
  }
  const filtered = MOCK_CICD_DEPLOYMENTS.filter(
    (row) =>
      matchEq(param(params, "repository_id"), row.repository_id) &&
      matchEq(param(params, "environment"), row.environment) &&
      matchEq(param(params, "commit_sha"), row.commit_sha) &&
      matchEq(param(params, "branch"), row.branch) &&
      matchEq(param(params, "status"), row.status) &&
      matchEq(param(params, "provider"), row.provider) &&
      matchEq(param(params, "scope_id"), row.scope_id),
  );
  const page = filtered.slice(offset, offset + limit);
  const truncated = offset + limit < filtered.length;
  return ok(
    {
      count: page.length,
      deployments: page,
      limit,
      ...(truncated ? { next_cursor: encodeOpaqueCursor(offset + limit) } : {}),
      truncated,
    },
    "ci_cd.deployments.list",
  );
}

function encodeOpaqueCursor(offset: number): string {
  return Buffer.from(JSON.stringify({ o: offset, v: 1 }), "utf8").toString("base64url");
}

function decodeOpaqueCursor(token: string): number | null {
  if (token === "") return 0;
  try {
    const parsed = JSON.parse(Buffer.from(token, "base64url").toString("utf8")) as {
      o?: unknown;
      v?: unknown;
    };
    if (
      parsed.v === 1 &&
      typeof parsed.o === "number" &&
      Number.isInteger(parsed.o) &&
      parsed.o >= 0
    ) {
      return parsed.o;
    }
    return null;
  } catch {
    return null;
  }
}

function param(params: URLSearchParams, key: string): string {
  return (params.get(key) ?? "").trim();
}

function matchEq(want: string, actual: string): boolean {
  return want === "" || want === actual;
}
