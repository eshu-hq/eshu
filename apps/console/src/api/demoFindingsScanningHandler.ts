// api/demoFindingsScanningHandler.ts
// Browser-safe demo handler for GET /api/v0/supply-chain/code-scanning/alerts
// and GET /api/v0/supply-chain/secret-scanning/alerts (#12791), mirroring Go
// validation, code-unit alert ordering, and filter-bound pagination using
// synchronous demo-local opaque cursor tokens (hashed filter fingerprint, not
// claiming SHA-256 byte-parity with Go's cursor.go).

import type { DemoFindingsResult } from "./demoFindingsFixtures";
import { demoCodeScanningAlertRows, demoSecretScanningAlertRows } from "./demoFindingsScanningData";

function q(params: URLSearchParams, key: string): string {
  return (params.get(key) ?? "").trim();
}

function parseStrictInt(raw: string): number | null {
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

function demoFilterDigest(parts: readonly string[]): string {
  const input = JSON.stringify(parts);
  let h1 = 0x811c9dc5;
  let h2 = 0x9e3779b1;
  let h3 = 0x85ebca6b;
  for (let i = 0; i < input.length; i += 1) {
    const ch = input.charCodeAt(i);
    h1 = Math.imul(h1 ^ ch, 0x01000193) >>> 0;
    h2 = Math.imul(h2 ^ (ch + i), 0x27d4eb2d) >>> 0;
    h3 = Math.imul(h3 ^ (ch * 31 + i), 0x165667b1) >>> 0;
  }
  return [h1, h2, h3].map((n) => n.toString(16).padStart(8, "0")).join("");
}

function encodeAlertCursor(fingerprint: string, k: AlertCursorKey): string {
  const payload = JSON.stringify({
    v: 1,
    f: fingerprint,
    u: k.providerUpdatedAt,
    k: k.alertKey,
    s: k.scopeId,
    p: k.provider,
    r: k.repositoryId,
  });
  return btoa(payload).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

function decodeAlertCursor(token: string, fingerprint: string): AlertCursorKey | null {
  try {
    const padded = token.replace(/-/g, "+").replace(/_/g, "/");
    const p = JSON.parse(atob(padded)) as Record<string, unknown>;
    if (
      p.v !== 1 ||
      p.f !== fingerprint ||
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

export function handleDemoScanningAlerts(
  params: URLSearchParams,
  kind: "code_scanning" | "secret_scanning",
): DemoFindingsResult {
  const capability =
    kind === "code_scanning"
      ? "supply_chain.code_scanning_alerts.list"
      : "supply_chain.secret_scanning_alerts.list";
  const rawLimit = q(params, "limit");
  let limit = 50;
  if (rawLimit !== "") {
    const parsed = parseStrictInt(rawLimit);
    if (parsed === null || parsed <= 0 || parsed > 200) {
      return { ok: false, capability, detail: "limit must be between 1 and 200" };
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
  const fingerprint = demoFilterDigest([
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
    after = decodeAlertCursor(rawCursor, fingerprint);
    if (after === null) {
      return {
        ok: false,
        capability,
        detail: "cursor is invalid or does not match query filters; restart paging without it",
      };
    }
  }

  const baseRows =
    kind === "code_scanning"
      ? demoCodeScanningAlertRows.filter(
          (r) =>
            (!repo || matchesRepo(r.repository_id, r.repository_name, repo)) &&
            (!state || r.state === state) &&
            (!severity || r.severity === severity) &&
            (!ruleId || r.rule_id === ruleId) &&
            (!provider || r.provider === provider) &&
            (!scopeId || r.scope_id === scopeId),
        )
      : demoSecretScanningAlertRows.filter(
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
      ? encodeAlertCursor(fingerprint, {
          providerUpdatedAt: last.provider_updated_at,
          alertKey: last.alert_key,
          scopeId: last.scope_id,
          provider: last.provider,
          repositoryId: last.repository_id,
        })
      : undefined;

  return {
    ok: true,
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
