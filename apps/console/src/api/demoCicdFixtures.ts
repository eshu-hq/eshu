// api/demoCicdFixtures.ts
// CI/CD workbench demo fixtures (count/inventory/list + runs/deployments).
// Split out of demoFixtures.ts and dynamically imported from demoRouter.ts
// (issue #5139) so this surface's payload weight only lands in a session
// that actually queries the CI/CD workbench.
import { demoDefaults, demoDigest } from "./demoFixtures";
import { optionalParamMatches } from "./demoRequestMatch";

export const cicdScopeMessage =
  "Demo CI/CD fixtures only cover repository:checkout-service in prod.";

export function isDemoCicdQuery(params: URLSearchParams): boolean {
  const outcome = (params.get("outcome") ?? "").trim();
  const outcomeOk = outcome === "" || outcome === "exact" || outcome === "derived";
  return (
    params.get("repository_id") === demoDefaults.cicd.repositoryId &&
    params.get("environment") === demoDefaults.cicd.environment &&
    optionalParamMatches(params, "provider", "github_actions") &&
    outcomeOk &&
    optionalParamMatches(params, "provider_run_id", "1234") &&
    optionalParamMatches(params, "run_id", "1234") &&
    optionalParamMatches(params, "artifact_digest", demoDigest) &&
    optionalParamMatches(params, "commit_sha", "abc123def456") &&
    optionalParamMatches(params, "image_ref", `registry.example/sample/checkout@${demoDigest}`)
  );
}

export const cicdCount = {
  by_environment: { prod: 2, staging: 1 },
  by_outcome: { derived: 1, exact: 2 },
  by_provider: { github_actions: 3 },
  scope: { repository_id: "repository:checkout-service" },
  total_correlations: 3,
} as const;

const demoInventoryBuckets = {
  environment: [
    { count: 2, dimension: "environment", value: "prod" },
    { count: 1, dimension: "environment", value: "staging" },
  ],
  outcome: [
    { count: 2, dimension: "outcome", value: "exact" },
    { count: 1, dimension: "outcome", value: "derived" },
  ],
  provider: [{ count: 3, dimension: "provider", value: "github_actions" }],
  repository_id: [{ count: 3, dimension: "repository_id", value: "repository:checkout-service" }],
} as const;

export type DemoCicdInventoryGroup = keyof typeof demoInventoryBuckets;

export const cicdInventory = {
  buckets: demoInventoryBuckets.outcome,
  count: demoInventoryBuckets.outcome.length,
  group_by: "outcome",
  limit: 25,
  next_offset: null,
  offset: 0,
  scope: { repository_id: "repository:checkout-service" },
  truncated: false,
} as const;

export function demoCicdInventoryResponse(
  params: URLSearchParams,
):
  | { readonly ok: true; readonly data: Record<string, unknown> }
  | { readonly ok: false; readonly detail: string } {
  const groupBy = (params.get("group_by") ?? "outcome").trim() || "outcome";
  if (!Object.hasOwn(demoInventoryBuckets, groupBy)) {
    return {
      detail: "group_by must be one of outcome, environment, repository_id, provider",
      ok: false,
    };
  }
  const limit = parseBoundedInt(params.get("limit"), 25, 1, 500);
  const offset = parseBoundedInt(params.get("offset"), 0, 0, 10000);
  const all = demoInventoryBuckets[groupBy as DemoCicdInventoryGroup];
  const buckets = all.slice(offset, offset + limit);
  const truncated = offset + limit < all.length;
  return {
    data: {
      buckets,
      count: buckets.length,
      group_by: groupBy,
      limit,
      next_offset: truncated ? offset + limit : null,
      offset,
      scope: { repository_id: "repository:checkout-service" },
      truncated,
    },
    ok: true,
  };
}

export const cicdList = {
  collector_readiness: {
    collector_kind: "ci_cd_run",
    counts: {
      results_returned: 1,
      results_truncated: false,
    },
    readiness_state: "ready_with_results",
  },
  correlations: [
    {
      artifact_digest: demoDigest,
      canonical_target: "checkout-service",
      canonical_writes: 4,
      commit_sha: "abc123def456",
      correlation_id: "cicd:checkout:1234",
      correlation_kind: "workflow_to_image_to_workload",
      environment: "prod",
      environment_evidence: "deploy_event",
      evidence_fact_ids: ["fact:workflow:checkout", "fact:image:checkout"],
      image_ref: `registry.example/sample/checkout@${demoDigest}`,
      outcome: "exact",
      provider: "github_actions",
      provenance_only: false,
      reason: "workflow artifact digest matched deployed checkout image",
      repository_id: "repository:checkout-service",
      run_attempt: "1",
      run_id: "1234",
    },
  ],
  count: 1,
  evidence_summary: {
    live_run_correlations: {
      count: 1,
      reason: "workflow run linked to image digest",
      state: "present",
      truncated: false,
    },
    missing_evidence: [],
    reason: "Demo fixture has workflow, artifact, and deployment evidence.",
    run_artifact_evidence: {
      ambiguous_count: 0,
      artifact_digest_count: 1,
      count: 1,
      image_ref_count: 1,
      reason: "digest match",
      state: "present",
      truncated: false,
    },
    static_workflow_artifacts: {
      ambiguous_count: 0,
      count: 1,
      evidence_class: "workflow_image_ref",
      image_ref_count: 1,
      paths: [".github/workflows/deploy.yml"],
      reason: "workflow publishes OCI image",
      state: "present",
      truncated: false,
      unresolved_count: 0,
    },
  },
  limit: 25,
  truncated: false,
} as const;

interface DemoRunRow {
  readonly actor: string;
  readonly branch: string;
  readonly commit_sha: string;
  readonly environment: string;
  readonly event: string;
  readonly fact_id: string;
  readonly observed_at: string;
  readonly provider: string;
  readonly provider_repository_id: string;
  readonly provider_updated_at: string;
  readonly repository_id: string;
  readonly result: string;
  readonly run_attempt: string;
  readonly run_id: string;
  readonly run_number: string;
  readonly scope_id: string;
  readonly started_at: string;
  readonly status: string;
  readonly triggering_actor: string;
  readonly url: string;
  readonly workflow_id: string;
  readonly workflow_name: string;
  readonly workflow_path: string;
}

const DEMO_RUNS: readonly DemoRunRow[] = [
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
    provider: "github_actions",
    provider_repository_id: "sample/checkout-service",
    provider_updated_at: "2026-04-02T11:45:10Z",
    repository_id: "repository:checkout-service",
    result: "failure",
    run_attempt: "2",
    run_id: "1233",
    run_number: "417",
    scope_id: "scope:github:sample",
    started_at: "2026-04-02T11:40:00Z",
    status: "completed",
    triggering_actor: "linus",
    url: "https://github.example.test/sample/checkout-service/actions/runs/1233",
    workflow_id: "wf-ci",
    workflow_name: "CI Verify",
    workflow_path: ".github/workflows/ci.yml",
  },
];

interface DemoDeploymentRow {
  readonly branch: string;
  readonly commit_sha: string;
  readonly deployment_id: string;
  readonly environment: string;
  readonly environment_url: string;
  readonly fact_id: string;
  readonly log_url: string;
  readonly observed_at: string;
  readonly original_environment: string;
  readonly production_environment: boolean;
  readonly provider: string;
  readonly provider_created_at: string;
  readonly provider_updated_at: string;
  readonly repository_id: string;
  readonly scope_id: string;
  readonly status: string;
  readonly status_id: string;
  readonly task: string;
  readonly transient_environment: boolean;
}

const DEMO_DEPLOYMENTS: readonly DemoDeploymentRow[] = [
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
    log_url: "https://github.example.test/sample/checkout-service/deployments/9003",
    observed_at: "2026-04-02T11:50:00Z",
    original_environment: "pr-417",
    production_environment: false,
    provider: "github_actions",
    provider_created_at: "2026-04-02T11:47:00Z",
    provider_updated_at: "2026-04-02T11:49:20Z",
    repository_id: "repository:checkout-service",
    scope_id: "scope:github:sample",
    status: "failure",
    status_id: "dep-status-9003-1",
    task: "deploy:preview",
    transient_environment: true,
  },
];

export function demoCicdRunsResponse(
  params: URLSearchParams,
):
  | { readonly ok: true; readonly data: Record<string, unknown> }
  | { readonly ok: false; readonly detail: string } {
  const limit = parseBoundedInt(params.get("limit"), 50, 1, 200);
  const offset = parseCursorOffset(params.get("cursor"));
  if (offset === null) {
    return {
      detail: "cursor is invalid or does not match query filters; restart paging without it",
      ok: false,
    };
  }
  const filtered = DEMO_RUNS.filter(
    (row) =>
      matchesFilter(params, "repository_id", row.repository_id) &&
      matchesFilter(params, "workflow_name", row.workflow_name) &&
      matchesFilter(params, "commit_sha", row.commit_sha) &&
      matchesFilter(params, "branch", row.branch) &&
      matchesFilter(params, "environment", row.environment) &&
      matchesFilter(params, "status", row.status) &&
      matchesFilter(params, "provider", row.provider) &&
      matchesFilter(params, "scope_id", row.scope_id),
  );
  const page = filtered.slice(offset, offset + limit);
  const truncated = offset + limit < filtered.length;
  return {
    data: {
      count: page.length,
      limit,
      ...(truncated ? { next_cursor: String(offset + limit) } : {}),
      runs: page,
      truncated,
    },
    ok: true,
  };
}

export function demoCicdDeploymentsResponse(
  params: URLSearchParams,
):
  | { readonly ok: true; readonly data: Record<string, unknown> }
  | { readonly ok: false; readonly detail: string } {
  const limit = parseBoundedInt(params.get("limit"), 50, 1, 200);
  const offset = parseCursorOffset(params.get("cursor"));
  if (offset === null) {
    return {
      detail: "cursor is invalid or does not match query filters; restart paging without it",
      ok: false,
    };
  }
  const filtered = DEMO_DEPLOYMENTS.filter(
    (row) =>
      matchesFilter(params, "repository_id", row.repository_id) &&
      matchesFilter(params, "environment", row.environment) &&
      matchesFilter(params, "commit_sha", row.commit_sha) &&
      matchesFilter(params, "branch", row.branch) &&
      matchesFilter(params, "status", row.status) &&
      matchesFilter(params, "provider", row.provider) &&
      matchesFilter(params, "scope_id", row.scope_id),
  );
  const page = filtered.slice(offset, offset + limit);
  const truncated = offset + limit < filtered.length;
  return {
    data: {
      count: page.length,
      deployments: page,
      limit,
      ...(truncated ? { next_cursor: String(offset + limit) } : {}),
      truncated,
    },
    ok: true,
  };
}

function matchesFilter(params: URLSearchParams, key: string, actual: string): boolean {
  const want = (params.get(key) ?? "").trim();
  return want === "" || actual === want;
}

function parseBoundedInt(raw: string | null, fallback: number, min: number, max: number): number {
  if (raw === null || raw.trim() === "") return fallback;
  const parsed = Number(raw);
  if (!Number.isFinite(parsed)) return fallback;
  return Math.max(min, Math.min(max, Math.trunc(parsed)));
}

function parseCursorOffset(raw: string | null): number | null {
  if (raw === null || raw.trim() === "") return 0;
  if (!/^\d+$/.test(raw.trim())) return null;
  const parsed = Number(raw.trim());
  return Number.isSafeInteger(parsed) && parsed >= 0 ? parsed : null;
}
