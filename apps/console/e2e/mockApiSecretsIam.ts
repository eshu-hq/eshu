// mockApiSecretsIam.ts — Wire-faithful Playwright mock handlers for all 5
// /api/v0/secrets-iam/* routes matching go/internal/query/secrets/ validation,
// exact filters, keyset cursors, and S3 external-principal grant posture.

import type { Route } from "playwright";
import { envelope, truth } from "./mockApi.ts";
import {
  MOCK_ACCESS_PATHS,
  MOCK_POSTURE_GAPS,
  MOCK_PRIVILEGE_OBSERVATIONS,
  MOCK_TRUST_CHAINS,
} from "./mockApiSecretsIamFixtures.ts";

export interface SecretsIamMockResult {
  readonly status: number;
  readonly body: Record<string, unknown>;
}

function badRequest(detail: string): SecretsIamMockResult {
  return { status: 400, body: { error: "Bad Request", detail } };
}

function ok(data: unknown, capability: string, basis = "semantic_facts"): SecretsIamMockResult {
  return {
    status: 200,
    body: {
      data,
      error: null,
      truth: { ...truth, basis, capability },
    },
  };
}

function parseLimit(params: URLSearchParams): number | SecretsIamMockResult {
  const raw = (params.get("limit") ?? "").trim();
  if (raw === "") return badRequest("limit is required");
  const parsed = /^\d+$/.test(raw) ? Number(raw) : NaN;
  if (!Number.isInteger(parsed) || parsed <= 0 || parsed > 200) {
    return badRequest("limit must be between 1 and 200");
  }
  return parsed;
}

function groupCounts<T>(rows: readonly T[], keyFn: (row: T) => string) {
  const counts = new Map<string, number>();
  for (const row of rows) {
    const key = keyFn(row) || "unknown";
    counts.set(key, (counts.get(key) ?? 0) + 1);
  }
  return [...counts.entries()]
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([bucket, count]) => ({ bucket, count }));
}

export function secretsIamMockResponse(
  path: string,
  method: string,
  params: URLSearchParams,
): SecretsIamMockResult | null {
  if (method !== "GET" || !path.startsWith("/api/v0/secrets-iam/")) return null;

  if (path === "/api/v0/secrets-iam/posture-summary") {
    const scopeId = (params.get("scope_id") ?? "").trim();
    if (!scopeId) return badRequest("scope_id is required");
    const chains = MOCK_TRUST_CHAINS.filter((r) => r.scope_id === scopeId);
    const paths = MOCK_ACCESS_PATHS.filter((r) => r.scope_id === scopeId);
    const privs = MOCK_PRIVILEGE_OBSERVATIONS.filter((r) => r.scope_id === scopeId);
    const gaps = MOCK_POSTURE_GAPS.filter((r) => r.scope_id === scopeId);
    const hasGrants = scopeId === "scope-prod";
    return ok(
      {
        scope_id: scopeId,
        summary: {
          identity_trust_chains_by_state: groupCounts(chains, (r) => r.state),
          secret_access_paths_by_state: groupCounts(paths, (r) => r.state),
          privilege_observations_by_risk_type: groupCounts(privs, (r) => r.risk_type),
          privilege_observations_by_severity: groupCounts(privs, (r) => r.severity),
          posture_gaps_by_gap_type: groupCounts(gaps, (r) => r.gap_type),
          ...(hasGrants
            ? {
                s3_external_principal_grant_posture: {
                  total_grants: 4,
                  public_grants: 1,
                  cross_account_grants: 2,
                  service_principal_grants: 1,
                  grants_by_outcome: [
                    { bucket: "allow_cross_account", count: 2 },
                    { bucket: "allow_public", count: 1 },
                    { bucket: "allow_service", count: 1 },
                  ],
                  grants_by_resolution_mode: [
                    { bucket: "exact_bucket_policy", count: 3 },
                    { bucket: "partial_condition", count: 1 },
                  ],
                },
              }
            : {}),
        },
      },
      "secrets_iam.posture_summary.read",
      hasGrants ? "hybrid" : "semantic_facts",
    );
  }

  if (path === "/api/v0/secrets-iam/identity-trust-chains") {
    const limit = parseLimit(params);
    if (typeof limit !== "number") return limit;
    const scopeId = (params.get("scope_id") ?? "").trim();
    const chainId = (params.get("chain_id") ?? "").trim();
    const workloadId = (params.get("workload_object_id") ?? "").trim();
    const saKey = (params.get("service_account_join_key") ?? "").trim();
    const roleFp = (params.get("iam_role_fingerprint") ?? "").trim();
    const state = (params.get("state") ?? "").trim();
    const afterId = (params.get("after_chain_id") ?? "").trim();
    if (!scopeId && !chainId && !workloadId && !saKey && !roleFp) {
      return badRequest(
        "scope_id, chain_id, workload_object_id, service_account_join_key, or iam_role_fingerprint is required",
      );
    }
    const matched = MOCK_TRUST_CHAINS.filter(
      (r) =>
        (!scopeId || r.scope_id === scopeId) &&
        (!chainId || r.chain_id === chainId) &&
        (!workloadId || r.workload_object_id === workloadId) &&
        (!saKey || r.service_account_join_key === saKey) &&
        (!roleFp || r.iam_role_fingerprint === roleFp) &&
        (!state || r.state === state) &&
        (!afterId || r.chain_id > afterId),
    );
    const page = matched.slice(0, limit);
    const truncated = matched.length > limit;
    const last = page[page.length - 1];
    return ok(
      {
        identity_trust_chains: page.map(({ scope_id: _s, ...row }) => {
          void _s;
          return row;
        }),
        count: page.length,
        limit,
        truncated,
        ...(truncated && last ? { next_cursor: { after_chain_id: last.chain_id } } : {}),
      },
      "secrets_iam.identity_trust_chains.list",
    );
  }

  if (path === "/api/v0/secrets-iam/secret-access-paths") {
    const limit = parseLimit(params);
    if (typeof limit !== "number") return limit;
    const scopeId = (params.get("scope_id") ?? "").trim();
    const pathId = (params.get("path_id") ?? "").trim();
    const chainId = (params.get("chain_id") ?? "").trim();
    const mountKey = (params.get("vault_mount_join_key") ?? "").trim();
    const state = (params.get("state") ?? "").trim();
    const afterId = (params.get("after_path_id") ?? "").trim();
    if (!scopeId && !pathId && !chainId && !mountKey) {
      return badRequest("scope_id, path_id, chain_id, or vault_mount_join_key is required");
    }
    const matched = MOCK_ACCESS_PATHS.filter(
      (r) =>
        (!scopeId || r.scope_id === scopeId) &&
        (!pathId || r.path_id === pathId) &&
        (!chainId || r.chain_id === chainId) &&
        (!mountKey || r.vault_mount_join_key === mountKey) &&
        (!state || r.state === state) &&
        (!afterId || r.path_id > afterId),
    );
    const page = matched.slice(0, limit);
    const truncated = matched.length > limit;
    const last = page[page.length - 1];
    return ok(
      {
        secret_access_paths: page.map(({ scope_id: _s, ...row }) => {
          void _s;
          return row;
        }),
        count: page.length,
        limit,
        truncated,
        ...(truncated && last ? { next_cursor: { after_path_id: last.path_id } } : {}),
      },
      "secrets_iam.secret_access_paths.list",
    );
  }

  if (path === "/api/v0/secrets-iam/privilege-posture-observations") {
    const limit = parseLimit(params);
    if (typeof limit !== "number") return limit;
    const scopeId = (params.get("scope_id") ?? "").trim();
    const obsId = (params.get("observation_id") ?? "").trim();
    const riskType = (params.get("risk_type") ?? "").trim();
    const severity = (params.get("severity") ?? "").trim();
    const state = (params.get("state") ?? "").trim();
    const afterId = (params.get("after_observation_id") ?? "").trim();
    if (!scopeId && !obsId) {
      return badRequest("scope_id or observation_id is required");
    }
    const matched = MOCK_PRIVILEGE_OBSERVATIONS.filter(
      (r) =>
        (!scopeId || r.scope_id === scopeId) &&
        (!obsId || r.observation_id === obsId) &&
        (!riskType || r.risk_type === riskType) &&
        (!severity || r.severity === severity) &&
        (!state || r.state === state) &&
        (!afterId || r.observation_id > afterId),
    );
    const page = matched.slice(0, limit);
    const truncated = matched.length > limit;
    const last = page[page.length - 1];
    return ok(
      {
        privilege_posture_observations: page.map(({ scope_id: _s, ...row }) => {
          void _s;
          return row;
        }),
        count: page.length,
        limit,
        truncated,
        ...(truncated && last
          ? { next_cursor: { after_observation_id: last.observation_id } }
          : {}),
      },
      "secrets_iam.privilege_posture_observations.list",
    );
  }

  if (path === "/api/v0/secrets-iam/posture-gaps") {
    const limit = parseLimit(params);
    if (typeof limit !== "number") return limit;
    const scopeId = (params.get("scope_id") ?? "").trim();
    const gapId = (params.get("gap_id") ?? "").trim();
    const gapType = (params.get("gap_type") ?? "").trim();
    const saKey = (params.get("service_account_join_key") ?? "").trim();
    const state = (params.get("state") ?? "").trim();
    const afterId = (params.get("after_gap_id") ?? "").trim();
    if (!scopeId && !gapId && !saKey) {
      return badRequest("scope_id, gap_id, or service_account_join_key is required");
    }
    const matched = MOCK_POSTURE_GAPS.filter(
      (r) =>
        (!scopeId || r.scope_id === scopeId) &&
        (!gapId || r.gap_id === gapId) &&
        (!gapType || r.gap_type === gapType) &&
        (!saKey || r.service_account_join_key === saKey) &&
        (!state || r.state === state) &&
        (!afterId || r.gap_id > afterId),
    );
    const page = matched.slice(0, limit);
    const truncated = matched.length > limit;
    const last = page[page.length - 1];
    return ok(
      {
        posture_gaps: page.map(({ scope_id: _s, ...row }) => {
          void _s;
          return row;
        }),
        count: page.length,
        limit,
        truncated,
        ...(truncated && last ? { next_cursor: { after_gap_id: last.gap_id } } : {}),
      },
      "secrets_iam.posture_gaps.list",
    );
  }

  return {
    status: 404,
    body: envelope(null, "secrets_iam.unknown") as unknown as Record<string, unknown>,
  };
}

export async function handleSecretsIamRoute(
  route: Route,
  path: string,
  method: string,
  params: URLSearchParams,
): Promise<boolean> {
  const result = secretsIamMockResponse(path, method, params);
  if (result === null) return false;
  await route.fulfill({
    status: result.status,
    contentType: "application/json",
    body: JSON.stringify(result.body),
  });
  return true;
}
