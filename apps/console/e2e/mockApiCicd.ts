// mockApiCicd.ts — Playwright mock handlers for the 3-tab CI/CD workbench:
//   - GET /api/v0/ci-cd/run-correlations/count
//   - GET /api/v0/ci-cd/run-correlations/inventory
//   - GET /api/v0/ci-cd/run-correlations
//   - GET /api/v0/ci-cd/runs
//   - GET /api/v0/ci-cd/deployments
//
// Mirrors go/internal/query/cicd/{handler,run_correlation_aggregates_handler,runs_handler}.go
// so E2E and unit tests exercise the exact Go wire contracts and validation rules.

import type { Route } from "playwright";
import { envelope } from "./mockApi.ts";

const VALID_OUTCOMES = new Set(["exact", "derived", "ambiguous", "unresolved", "rejected"]);
const VALID_GROUP_BY = new Set(["outcome", "environment", "repository_id", "provider"]);

export interface MockCorrelationRow {
  readonly artifact_digest: string;
  readonly canonical_target: string;
  readonly canonical_writes: number;
  readonly commit_sha: string;
  readonly correlation_id: string;
  readonly correlation_kind: string;
  readonly environment: string;
  readonly environment_evidence: "deploy_event" | "declared" | "";
  readonly evidence_fact_ids: readonly string[];
  readonly image_ref: string;
  readonly outcome: string;
  readonly provider: string;
  readonly provenance_only: boolean;
  readonly reason: string;
  readonly repository_id: string;
  readonly run_attempt: string;
  readonly run_id: string;
  readonly scope_id: string;
}

export const MOCK_CICD_CORRELATIONS: readonly MockCorrelationRow[] = [
  {
    artifact_digest: "sha256:abc1234567890def0001",
    canonical_target: "checkout-service",
    canonical_writes: 4,
    commit_sha: "abc123def456",
    correlation_id: "corr:001",
    correlation_kind: "workflow_to_image_to_workload",
    environment: "prod",
    environment_evidence: "deploy_event",
    evidence_fact_ids: ["fact:run:1234", "fact:deploy:9001"],
    image_ref: "registry.example/sample/checkout@sha256:abc1234567890def0001",
    outcome: "exact",
    provider: "github_actions",
    provenance_only: false,
    reason: "workflow artifact digest matched deployed checkout image",
    repository_id: "repository:checkout-service",
    run_attempt: "1",
    run_id: "1234",
    scope_id: "scope:github:sample",
  },
  {
    artifact_digest: "sha256:def4567890abc1230002",
    canonical_target: "payments-api",
    canonical_writes: 2,
    commit_sha: "def789abc012",
    correlation_id: "corr:002",
    correlation_kind: "workflow_to_image",
    environment: "staging",
    environment_evidence: "declared",
    evidence_fact_ids: ["fact:run:2201"],
    image_ref: "registry.example/sample/payments@sha256:def4567890abc1230002",
    outcome: "derived",
    provider: "github_actions",
    provenance_only: false,
    reason: "workflow job declared staging environment without deployment event",
    repository_id: "repository:payments-api",
    run_attempt: "1",
    run_id: "2201",
    scope_id: "scope:github:sample",
  },
  {
    artifact_digest: "",
    canonical_target: "checkout-service",
    canonical_writes: 0,
    commit_sha: "9911aa22bb33",
    correlation_id: "corr:003",
    correlation_kind: "workflow_run",
    environment: "staging",
    environment_evidence: "declared",
    evidence_fact_ids: ["fact:run:1233"],
    image_ref: "registry.example/sample/checkout:pr-417",
    outcome: "ambiguous",
    provider: "gitlab_ci",
    provenance_only: true,
    reason: "multiple candidate image tags matched workflow job output",
    repository_id: "repository:checkout-service",
    run_attempt: "2",
    run_id: "1233",
    scope_id: "scope:gitlab:sample",
  },
];

export const MOCK_CICD_RUNS = [
  {
    actor: "release-bot",
    branch: "main",
    commit_sha: "abc123def456",
    environment: "prod",
    event: "push",
    fact_id: "fact:run:checkout:1234",
    observed_at: "2026-04-02T14:21:00Z",
    provider: "github_actions",
    provider_repository_id: "sample/checkout-service",
    provider_updated_at: "2026-04-02T14:20:45Z",
    repository_id: "repository:checkout-service",
    result: "success",
    run_attempt: "1",
    run_id: "1234",
    run_number: "418",
    scope_id: "scope:github:sample",
    started_at: "2026-04-02T14:15:00Z",
    status: "completed",
    triggering_actor: "ada",
    url: "https://github.example.test/sample/checkout-service/actions/runs/1234",
    workflow_id: "wf-deploy",
    workflow_name: "Build and Deploy",
    workflow_path: ".github/workflows/deploy.yml",
  },
  {
    actor: "ci-runner",
    branch: "main",
    commit_sha: "def789abc012",
    environment: "staging",
    event: "push",
    fact_id: "fact:run:payments:2201",
    observed_at: "2026-04-02T13:10:00Z",
    provider: "github_actions",
    provider_repository_id: "sample/payments-api",
    provider_updated_at: "2026-04-02T13:09:30Z",
    repository_id: "repository:payments-api",
    result: "success",
    run_attempt: "1",
    run_id: "2201",
    run_number: "194",
    scope_id: "scope:github:sample",
    started_at: "2026-04-02T13:02:00Z",
    status: "completed",
    triggering_actor: "grace",
    url: "https://github.example.test/sample/payments-api/actions/runs/2201",
    workflow_id: "wf-release",
    workflow_name: "Release Payments API",
    workflow_path: ".github/workflows/release.yml",
  },
  {
    actor: "ci-runner",
    branch: "feat/retry-policy",
    commit_sha: "9911aa22bb33",
    environment: "staging",
    event: "pull_request",
    fact_id: "fact:run:checkout:1233",
    observed_at: "2026-04-02T11:46:00Z",
    provider: "gitlab_ci",
    provider_repository_id: "sample/checkout-service",
    provider_updated_at: "2026-04-02T11:45:10Z",
    repository_id: "repository:checkout-service",
    result: "failure",
    run_attempt: "2",
    run_id: "1233",
    run_number: "417",
    scope_id: "scope:gitlab:sample",
    started_at: "2026-04-02T11:40:00Z",
    status: "completed",
    triggering_actor: "linus",
    url: "https://gitlab.example.test/sample/checkout-service/-/pipelines/1233",
    workflow_id: "wf-ci",
    workflow_name: "CI Verify",
    workflow_path: ".gitlab-ci.yml",
  },
] as const;

export const MOCK_CICD_DEPLOYMENTS = [
  {
    branch: "main",
    commit_sha: "abc123def456",
    deployment_id: "dep-9001",
    environment: "prod",
    environment_url: "https://checkout.example.test",
    fact_id: "fact:deploy:checkout:9001",
    log_url: "https://github.example.test/sample/checkout-service/deployments/9001",
    observed_at: "2026-04-02T14:22:00Z",
    original_environment: "production",
    production_environment: true,
    provider: "github_actions",
    provider_created_at: "2026-04-02T14:21:10Z",
    provider_updated_at: "2026-04-02T14:21:55Z",
    repository_id: "repository:checkout-service",
    scope_id: "scope:github:sample",
    status: "success",
    status_id: "dep-status-9001-2",
    task: "deploy",
    transient_environment: false,
  },
  {
    branch: "main",
    commit_sha: "def789abc012",
    deployment_id: "dep-9002",
    environment: "staging",
    environment_url: "https://payments-staging.example.test",
    fact_id: "fact:deploy:payments:9002",
    log_url: "https://github.example.test/sample/payments-api/deployments/9002",
    observed_at: "2026-04-02T13:12:00Z",
    original_environment: "staging",
    production_environment: false,
    provider: "github_actions",
    provider_created_at: "2026-04-02T13:10:30Z",
    provider_updated_at: "2026-04-02T13:11:45Z",
    repository_id: "repository:payments-api",
    scope_id: "scope:github:sample",
    status: "success",
    status_id: "dep-status-9002-1",
    task: "deploy",
    transient_environment: false,
  },
  {
    branch: "feat/retry-policy",
    commit_sha: "9911aa22bb33",
    deployment_id: "dep-9003",
    environment: "preview",
    environment_url: "https://preview-417.checkout.example.test",
    fact_id: "fact:deploy:checkout:9003",
    log_url: "https://gitlab.example.test/sample/checkout-service/deployments/9003",
    observed_at: "2026-04-02T11:50:00Z",
    original_environment: "pr-417",
    production_environment: false,
    provider: "gitlab_ci",
    provider_created_at: "2026-04-02T11:47:00Z",
    provider_updated_at: "2026-04-02T11:49:20Z",
    repository_id: "repository:checkout-service",
    scope_id: "scope:gitlab:sample",
    status: "failure",
    status_id: "dep-status-9003-1",
    task: "deploy:preview",
    transient_environment: true,
  },
] as const;

export function cicdMockBody(path: string, method: string, params: URLSearchParams) {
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
  const body = cicdMockBody(path, method, params);
  if (body === null) return false;
  const status = body.error === null ? 200 : 400;
  await route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
  return true;
}

function badRequest(capability: string, message: string) {
  return envelope(null, capability, { code: "bad_request", message });
}

function validateOutcome(params: URLSearchParams): string | null {
  const outcome = param(params, "outcome");
  if (outcome !== "" && !VALID_OUTCOMES.has(outcome)) {
    return "outcome must be one of exact, derived, ambiguous, unresolved, rejected";
  }
  return null;
}

function parseIntStrict(raw: string, min: number, max: number, label: string): number | string {
  if (!/^-?\d+$/.test(raw)) return `${label} must be an integer`;
  const parsed = Number(raw);
  if (!Number.isSafeInteger(parsed) || parsed < min || parsed > max) {
    return `${label} must be between ${min} and ${max}`;
  }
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

function countResponse(params: URLSearchParams) {
  const cap = "ci_cd.run_correlations.aggregate";
  const err = validateOutcome(params);
  if (err !== null) return badRequest(cap, err);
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
  return envelope(
    {
      by_environment: byEnvironment,
      by_outcome: byOutcome,
      by_provider: byProvider,
      scope: aggregateScope(params),
      total_correlations: rows.length,
    },
    cap,
  );
}

function inventoryResponse(params: URLSearchParams) {
  const cap = "ci_cd.run_correlations.aggregate";
  const groupBy = param(params, "group_by") || "outcome";
  if (!VALID_GROUP_BY.has(groupBy)) {
    return badRequest(cap, "group_by must be one of outcome, environment, repository_id, provider");
  }
  const outcomeErr = validateOutcome(params);
  if (outcomeErr !== null) return badRequest(cap, outcomeErr);
  const rawLimit = param(params, "limit");
  const limit = rawLimit === "" ? 100 : parseIntStrict(rawLimit, 1, 500, "limit");
  if (typeof limit === "string") return badRequest(cap, limit);
  const rawOffset = param(params, "offset");
  const offset = rawOffset === "" ? 0 : parseIntStrict(rawOffset, 0, 10000, "offset");
  if (typeof offset === "string") return badRequest(cap, offset);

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
  return envelope(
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
    cap,
  );
}

function listCorrelationsResponse(params: URLSearchParams) {
  const cap = "ci_cd.run_correlations.list";
  const rawLimit = param(params, "limit");
  if (rawLimit === "") return badRequest(cap, "limit is required");
  const limit = parseIntStrict(rawLimit, 1, 200, "limit");
  if (typeof limit === "string") return badRequest(cap, limit);

  const outcomeErr = validateOutcome(params);
  if (outcomeErr !== null) return badRequest(cap, outcomeErr);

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
      cap,
      "scope_id, repository_id, commit_sha, provider_run_id, artifact_digest, image_ref, or environment is required",
    );
  }
  if (runId !== "" && param(params, "provider") === "" && !hasDisambiguator) {
    return badRequest(cap, "provider is required when provider_run_id is the only anchor");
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

  return envelope(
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
    cap,
  );
}

function listRunsResponse(params: URLSearchParams) {
  const cap = "ci_cd.runs.list";
  const rawLimit = param(params, "limit");
  const limit = rawLimit === "" ? 50 : parseIntStrict(rawLimit, 1, 200, "limit");
  if (typeof limit === "string") return badRequest(cap, limit);
  const offset = decodeOpaqueCursor(param(params, "cursor"));
  if (offset === null) {
    return badRequest(
      cap,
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
  return envelope(
    {
      count: page.length,
      limit,
      ...(truncated ? { next_cursor: encodeOpaqueCursor(offset + limit) } : {}),
      runs: page,
      truncated,
    },
    cap,
  );
}

function listDeploymentsResponse(params: URLSearchParams) {
  const cap = "ci_cd.deployments.list";
  const rawLimit = param(params, "limit");
  const limit = rawLimit === "" ? 50 : parseIntStrict(rawLimit, 1, 200, "limit");
  if (typeof limit === "string") return badRequest(cap, limit);
  const offset = decodeOpaqueCursor(param(params, "cursor"));
  if (offset === null) {
    return badRequest(
      cap,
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
  return envelope(
    {
      count: page.length,
      deployments: page,
      limit,
      ...(truncated ? { next_cursor: encodeOpaqueCursor(offset + limit) } : {}),
      truncated,
    },
    cap,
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
