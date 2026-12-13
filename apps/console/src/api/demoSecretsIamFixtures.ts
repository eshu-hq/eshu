// api/demoSecretsIamFixtures.ts
// Dynamically imported wire-faithful demo handlers for all 5
// /api/v0/secrets-iam/* routes, matching go/internal/query/secrets/ validation,
// exact filters, keyset cursors, and S3 external-principal grant posture.

import {
  DEMO_ACCESS_PATHS,
  DEMO_POSTURE_GAPS,
  DEMO_PRIVILEGE_OBSERVATIONS,
  DEMO_S3_GRANT_POSTURE,
  DEMO_TRUST_CHAINS,
} from "./demoSecretsIamData";

export type DemoSecretsOutcome =
  | { readonly ok: true; readonly capability: string; readonly data: Record<string, unknown> }
  | { readonly ok: false; readonly capability: string; readonly detail: string };

function parseLimit(params: URLSearchParams): number | string {
  const raw = (params.get("limit") ?? "").trim();
  if (raw === "") return "limit is required";
  const parsed = /^\d+$/.test(raw) ? Number(raw) : NaN;
  if (!Number.isInteger(parsed) || parsed <= 0 || parsed > 200) {
    return "limit must be between 1 and 200";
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

function stripScope<T extends { readonly scope_id: string }>(row: T): Omit<T, "scope_id"> {
  const { scope_id: _s, ...rest } = row;
  void _s;
  return rest;
}

export function demoSecretsIamResponse(
  path: string,
  params: URLSearchParams,
): DemoSecretsOutcome | null {
  if (path === "/api/v0/secrets-iam/posture-summary") {
    const scopeId = (params.get("scope_id") ?? "").trim();
    if (!scopeId) {
      return {
        ok: false,
        capability: "secrets_iam.posture_summary.read",
        detail: "scope_id is required",
      };
    }
    const chains = DEMO_TRUST_CHAINS.filter((r) => r.scope_id === scopeId);
    const paths = DEMO_ACCESS_PATHS.filter((r) => r.scope_id === scopeId);
    const privs = DEMO_PRIVILEGE_OBSERVATIONS.filter((r) => r.scope_id === scopeId);
    const gaps = DEMO_POSTURE_GAPS.filter((r) => r.scope_id === scopeId);
    return {
      ok: true,
      capability: "secrets_iam.posture_summary.read",
      data: {
        scope_id: scopeId,
        summary: {
          identity_trust_chains_by_state: groupCounts(chains, (r) => r.state),
          secret_access_paths_by_state: groupCounts(paths, (r) => r.state),
          privilege_observations_by_risk_type: groupCounts(privs, (r) => r.risk_type),
          privilege_observations_by_severity: groupCounts(privs, (r) => r.severity),
          posture_gaps_by_gap_type: groupCounts(gaps, (r) => r.gap_type),
          ...(scopeId === "scope-prod"
            ? { s3_external_principal_grant_posture: DEMO_S3_GRANT_POSTURE }
            : {}),
        },
      },
    };
  }

  if (path === "/api/v0/secrets-iam/identity-trust-chains") {
    const cap = "secrets_iam.identity_trust_chains.list";
    const limit = parseLimit(params);
    if (typeof limit === "string") return { ok: false, capability: cap, detail: limit };
    const scopeId = (params.get("scope_id") ?? "").trim();
    const chainId = (params.get("chain_id") ?? "").trim();
    const workloadId = (params.get("workload_object_id") ?? "").trim();
    const saKey = (params.get("service_account_join_key") ?? "").trim();
    const roleFp = (params.get("iam_role_fingerprint") ?? "").trim();
    const state = (params.get("state") ?? "").trim();
    const afterId = (params.get("after_chain_id") ?? "").trim();
    if (!scopeId && !chainId && !workloadId && !saKey && !roleFp) {
      return {
        ok: false,
        capability: cap,
        detail:
          "scope_id, chain_id, workload_object_id, service_account_join_key, or iam_role_fingerprint is required",
      };
    }
    const matched = DEMO_TRUST_CHAINS.filter(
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
    return {
      ok: true,
      capability: cap,
      data: {
        identity_trust_chains: page.map(stripScope),
        count: page.length,
        limit,
        truncated,
        ...(truncated && last ? { next_cursor: { after_chain_id: last.chain_id } } : {}),
      },
    };
  }

  if (path === "/api/v0/secrets-iam/secret-access-paths") {
    const cap = "secrets_iam.secret_access_paths.list";
    const limit = parseLimit(params);
    if (typeof limit === "string") return { ok: false, capability: cap, detail: limit };
    const scopeId = (params.get("scope_id") ?? "").trim();
    const pathId = (params.get("path_id") ?? "").trim();
    const chainId = (params.get("chain_id") ?? "").trim();
    const mountKey = (params.get("vault_mount_join_key") ?? "").trim();
    const state = (params.get("state") ?? "").trim();
    const afterId = (params.get("after_path_id") ?? "").trim();
    if (!scopeId && !pathId && !chainId && !mountKey) {
      return {
        ok: false,
        capability: cap,
        detail: "scope_id, path_id, chain_id, or vault_mount_join_key is required",
      };
    }
    const matched = DEMO_ACCESS_PATHS.filter(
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
    return {
      ok: true,
      capability: cap,
      data: {
        secret_access_paths: page.map(stripScope),
        count: page.length,
        limit,
        truncated,
        ...(truncated && last ? { next_cursor: { after_path_id: last.path_id } } : {}),
      },
    };
  }

  if (path === "/api/v0/secrets-iam/privilege-posture-observations") {
    const cap = "secrets_iam.privilege_posture_observations.list";
    const limit = parseLimit(params);
    if (typeof limit === "string") return { ok: false, capability: cap, detail: limit };
    const scopeId = (params.get("scope_id") ?? "").trim();
    const obsId = (params.get("observation_id") ?? "").trim();
    const riskType = (params.get("risk_type") ?? "").trim();
    const severity = (params.get("severity") ?? "").trim();
    const state = (params.get("state") ?? "").trim();
    const afterId = (params.get("after_observation_id") ?? "").trim();
    if (!scopeId && !obsId) {
      return { ok: false, capability: cap, detail: "scope_id or observation_id is required" };
    }
    const matched = DEMO_PRIVILEGE_OBSERVATIONS.filter(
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
    return {
      ok: true,
      capability: cap,
      data: {
        privilege_posture_observations: page.map(stripScope),
        count: page.length,
        limit,
        truncated,
        ...(truncated && last
          ? { next_cursor: { after_observation_id: last.observation_id } }
          : {}),
      },
    };
  }

  if (path === "/api/v0/secrets-iam/posture-gaps") {
    const cap = "secrets_iam.posture_gaps.list";
    const limit = parseLimit(params);
    if (typeof limit === "string") return { ok: false, capability: cap, detail: limit };
    const scopeId = (params.get("scope_id") ?? "").trim();
    const gapId = (params.get("gap_id") ?? "").trim();
    const gapType = (params.get("gap_type") ?? "").trim();
    const saKey = (params.get("service_account_join_key") ?? "").trim();
    const state = (params.get("state") ?? "").trim();
    const afterId = (params.get("after_gap_id") ?? "").trim();
    if (!scopeId && !gapId && !saKey) {
      return {
        ok: false,
        capability: cap,
        detail: "scope_id, gap_id, or service_account_join_key is required",
      };
    }
    const matched = DEMO_POSTURE_GAPS.filter(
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
    return {
      ok: true,
      capability: cap,
      data: {
        posture_gaps: page.map(stripScope),
        count: page.length,
        limit,
        truncated,
        ...(truncated && last ? { next_cursor: { after_gap_id: last.gap_id } } : {}),
      },
    };
  }

  return null;
}
