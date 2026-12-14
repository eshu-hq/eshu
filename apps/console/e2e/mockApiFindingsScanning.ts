// mockApiFindingsScanning.ts — Wire-faithful E2E mock logic for
// GET /api/v0/supply-chain/code-scanning/alerts and
// GET /api/v0/supply-chain/secret-scanning/alerts (#12791).
// Uses SHA-256 12-byte hex filter digest binding matching Go's cursor.go.

import { createHash } from "node:crypto";

import type { MockFindingsResponse } from "./mockApiFindingsCloud.ts";
import {
  MOCK_CODE_SCANNING_ALERTS,
  MOCK_SECRET_SCANNING_ALERTS,
} from "./mockApiFindingsScanningData.ts";

function q(params: URLSearchParams, key: string): string {
  return (params.get(key) ?? "").trim();
}

function parseIntStrict(raw: string): number | null {
  if (!/^-?\d+$/.test(raw)) return null;
  const n = Number(raw);
  return Number.isSafeInteger(n) ? n : null;
}

interface AlertCursorKey {
  readonly alertKey: string;
  readonly provider: string;
  readonly providerUpdatedAt: string;
  readonly repositoryId: string;
  readonly scopeId: string;
}

function filterHash(parts: readonly string[]): string {
  // Matches Go's alertFilterDigest in cursor.go: sha256(json.Marshal([]string{...}))[:12] hex.
  return createHash("sha256").update(JSON.stringify(parts)).digest("hex").slice(0, 24);
}

function encodeCursor(hash: string, key: AlertCursorKey): string {
  const json = JSON.stringify({
    v: 1,
    f: hash,
    u: key.providerUpdatedAt,
    k: key.alertKey,
    s: key.scopeId,
    p: key.provider,
    r: key.repositoryId,
  });
  return Buffer.from(json, "utf8").toString("base64url");
}

function decodeCursor(token: string, expectedHash: string): AlertCursorKey | null {
  try {
    const raw = Buffer.from(token, "base64url").toString("utf8");
    const p = JSON.parse(raw) as Record<string, unknown>;
    if (
      p.v !== 1 ||
      p.f !== expectedHash ||
      typeof p.k !== "string" ||
      typeof p.s !== "string" ||
      typeof p.r !== "string" ||
      !p.k ||
      !p.s ||
      !p.r
    ) {
      return null;
    }
    return {
      providerUpdatedAt: typeof p.u === "string" ? p.u : "",
      alertKey: p.k,
      scopeId: p.s,
      provider: typeof p.p === "string" ? p.p : "",
      repositoryId: p.r,
    };
  } catch {
    return null;
  }
}

function compareAlertOrder(a: AlertCursorKey, b: AlertCursorKey): number {
  if (a.providerUpdatedAt !== b.providerUpdatedAt) {
    // Postgres orders `provider_updated_at DESC` with NULLS FIRST.
    if (a.providerUpdatedAt === "") return -1;
    if (b.providerUpdatedAt === "") return 1;
    return a.providerUpdatedAt > b.providerUpdatedAt ? -1 : 1;
  }
  for (const [x, y] of [
    [a.alertKey, b.alertKey],
    [a.scopeId, b.scopeId],
    [a.provider, b.provider],
    [a.repositoryId, b.repositoryId],
  ] as const) {
    if (x !== y) return x < y ? -1 : 1;
  }
  return 0;
}

function matchesRepo(repoId: string, repoName: string, query: string): boolean {
  if (repoId === query || repoName === query) return true;
  const bare = query.replace(/^repository:/, "");
  return repoId === `repository:${bare}` || repoName.endsWith(`/${bare}`);
}

export function buildScanningAlertsResponse(
  params: URLSearchParams,
  kind: "code_scanning" | "secret_scanning",
): MockFindingsResponse {
  const capability =
    kind === "code_scanning"
      ? "supply_chain.code_scanning_alerts.list"
      : "supply_chain.secret_scanning_alerts.list";

  const rawLimit = q(params, "limit");
  let limit = 50;
  if (rawLimit !== "") {
    const parsed = parseIntStrict(rawLimit);
    if (parsed === null || parsed <= 0 || parsed > 200) {
      return { status: 400, capability, error: "limit must be between 1 and 200" };
    }
    limit = parsed;
  }

  const repo = q(params, "repository_id");
  const state = q(params, "state");
  const severity = q(params, "severity");
  const ruleId = q(params, "rule_id");
  const secretType = q(params, "secret_type");
  const validity = q(params, "validity");
  const resolution = q(params, "resolution");
  const provider = q(params, "provider");
  const scopeId = q(params, "scope_id");
  const hash = filterHash([
    kind,
    repo,
    state,
    severity,
    ruleId,
    secretType,
    validity,
    resolution,
    provider,
    scopeId,
  ]);

  const rawCursor = q(params, "cursor");
  let after: AlertCursorKey | null = null;
  if (rawCursor !== "") {
    after = decodeCursor(rawCursor, hash);
    if (after === null) {
      return {
        status: 400,
        capability,
        error: "cursor is invalid or does not match query filters; restart paging without it",
      };
    }
  }

  const baseRows =
    kind === "code_scanning"
      ? MOCK_CODE_SCANNING_ALERTS.filter(
          (r) =>
            (!repo || matchesRepo(r.repository_id, r.repository_name, repo)) &&
            (!state || r.state === state) &&
            (!severity || r.severity === severity) &&
            (!ruleId || r.rule_id === ruleId) &&
            (!provider || r.provider === provider) &&
            (!scopeId || r.scope_id === scopeId),
        )
      : MOCK_SECRET_SCANNING_ALERTS.filter(
          (r) =>
            (!repo || matchesRepo(r.repository_id, r.repository_name, repo)) &&
            (!state || r.state === state) &&
            (!secretType || r.secret_type === secretType) &&
            (!validity || r.validity === validity) &&
            (!resolution || (r.resolution ?? "") === resolution) &&
            (!provider || r.provider === provider) &&
            (!scopeId || r.scope_id === scopeId),
        );

  const ordered = baseRows
    .slice()
    .sort((a, b) =>
      compareAlertOrder(
        {
          providerUpdatedAt: a.provider_updated_at,
          alertKey: a.alert_key,
          scopeId: a.scope_id,
          provider: a.provider,
          repositoryId: a.repository_id,
        },
        {
          providerUpdatedAt: b.provider_updated_at,
          alertKey: b.alert_key,
          scopeId: b.scope_id,
          provider: b.provider,
          repositoryId: b.repository_id,
        },
      ),
    )
    .filter(
      (r) =>
        after === null ||
        compareAlertOrder(
          {
            providerUpdatedAt: r.provider_updated_at,
            alertKey: r.alert_key,
            scopeId: r.scope_id,
            provider: r.provider,
            repositoryId: r.repository_id,
          },
          after,
        ) > 0,
    );

  const truncated = ordered.length > limit;
  const alerts = truncated ? ordered.slice(0, limit) : ordered;
  const last = alerts[alerts.length - 1];
  const nextCursor =
    truncated && last
      ? encodeCursor(hash, {
          providerUpdatedAt: last.provider_updated_at,
          alertKey: last.alert_key,
          scopeId: last.scope_id,
          provider: last.provider,
          repositoryId: last.repository_id,
        })
      : undefined;

  return {
    status: 200,
    capability,
    data: {
      alerts,
      count: alerts.length,
      limit,
      truncated,
      ...(kind === "secret_scanning" ? { metadata_only: true } : {}),
      ...(nextCursor ? { next_cursor: nextCursor } : {}),
    },
  };
}
