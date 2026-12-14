// api/demoReplatformingFixtures.ts
// Go-parity request validation and responses for the four replatforming
// routes (#12820), shared by the demo router (dynamically imported) and the
// Playwright mock (apps/console/e2e/mockApiReplatforming.ts). Validation order
// and messages mirror go/internal/query/iac:
//   ReadJSONPositiveLimit (strict keys, limit >= 1) -> normalizeReplatformingScope
//   (plans only) -> normalizeIaCManagementRequest (finding kinds, anchor,
//   account id, region) -> clamp limit to [1, 500] default 100, offset >= 0.
// GET /selectors validates limit 1..200 and offset 0..10000 from the query.

import {
  DEMO_REPLATFORMING_SCOPES,
  demoReplatformingFindings,
  ownershipWire,
  planWire,
  REPLATFORMING_FINDING_KINDS,
  rollupsWire,
  type DemoReplatformingFinding,
  type DemoReplatformingWindow,
} from "./demoReplatformingData";
import {
  demoReplatformingPostureResponse,
  demoReplatformingRogueResponse,
} from "./demoReplatformingPosture";

export const REPLATFORMING_CAPABILITIES = {
  ownership: "replatforming.ownership.candidates",
  plan: "replatforming.plan.readiness",
  rollups: "replatforming.rollups.readiness",
  selectors: "replatforming.selector_inventory",
} as const;

/**
 * A Go-shaped outcome. `shape: "plain"` is querycontract.WriteError's
 * {"error": "Bad Request", "detail": ...}; `shape: "envelope"` is
 * WriteErrorEnvelope's {"error": {"code", "message"}}.
 */
export type ReplatformingWireOutcome =
  | { readonly capability: string; readonly data: unknown; readonly ok: true }
  | {
      readonly capability: string;
      readonly code: string;
      readonly detail: string;
      readonly ok: false;
      readonly shape: "envelope" | "plain";
      readonly status: number;
    };

const managementKeys = new Set([
  "scope_id",
  "account_id",
  "region",
  "arn",
  "resource_id",
  "finding_kinds",
  "limit",
  "offset",
]);
const planKeys = new Set([
  ...managementKeys,
  "scope_kind",
  "service_name",
  "workload_id",
  "repo_id",
  "environment",
]);
const scopeKinds = new Set([
  "account",
  "region",
  "service",
  "workload",
  "repository",
  "environment",
  "resource",
]);
const allowedFindingKinds = new Set([
  ...REPLATFORMING_FINDING_KINDS,
  "image_version_drift",
  "value_comparison_inconclusive",
]);
const intKeys = new Set(["limit", "offset"]);

const DEMO_FINDINGS = demoReplatformingFindings(60);

export function demoReplatformingResponse(
  method: string,
  path: string,
  params: URLSearchParams,
  body: unknown,
): ReplatformingWireOutcome | null {
  return replatformingWireResponse(method, path, params, body, DEMO_FINDINGS);
}

export function replatformingWireResponse(
  method: string,
  path: string,
  params: URLSearchParams,
  body: unknown,
  findings: readonly DemoReplatformingFinding[],
): ReplatformingWireOutcome | null {
  if (method === "GET" && path === "/api/v0/replatforming/posture") {
    return demoReplatformingPostureResponse(params);
  }
  if (method === "GET" && path === "/api/v0/replatforming/rogue-resources") {
    return demoReplatformingRogueResponse(params);
  }
  if (method === "GET" && path === "/api/v0/replatforming/selectors") {
    return selectorsResponse(params, findings);
  }
  if (method !== "POST") return null;
  if (path === "/api/v0/replatforming/rollups") {
    return sectionResponse(REPLATFORMING_CAPABILITIES.rollups, body, managementKeys, findings);
  }
  if (path === "/api/v0/replatforming/plans") {
    return sectionResponse(REPLATFORMING_CAPABILITIES.plan, body, planKeys, findings);
  }
  if (path === "/api/v0/replatforming/ownership-packets") {
    return sectionResponse(REPLATFORMING_CAPABILITIES.ownership, body, managementKeys, findings);
  }
  return null;
}

function badRequest(capability: string, detail: string): ReplatformingWireOutcome {
  return { capability, code: "invalid_argument", detail, ok: false, shape: "plain", status: 400 };
}

function sectionResponse(
  capability: string,
  rawBody: unknown,
  allowedKeys: ReadonlySet<string>,
  findings: readonly DemoReplatformingFinding[],
): ReplatformingWireOutcome {
  if (rawBody === null || typeof rawBody !== "object" || Array.isArray(rawBody)) {
    return badRequest(capability, "invalid JSON: request body must be a JSON object");
  }
  const body = rawBody as Readonly<Record<string, unknown>>;
  for (const key of Object.keys(body)) {
    if (!allowedKeys.has(key))
      return badRequest(capability, `invalid JSON: json: unknown field "${key}"`);
    const value = body[key];
    if (intKeys.has(key) && value !== null && !Number.isInteger(value)) {
      const goStruct = allowedKeys === planKeys ? "replatformingPlanRequest" : "managementRequest";
      return badRequest(
        capability,
        `invalid JSON: json: cannot unmarshal ${goJSONKind(value)} into Go struct field ${goStruct}.${key} of type int`,
      );
    }
  }
  if (typeof body.limit === "number" && body.limit < 1) {
    return badRequest(capability, "limit must be >= 1");
  }
  let scopeKind = "";
  if (allowedKeys === planKeys) {
    scopeKind = text(body.scope_kind).toLowerCase();
    if (scopeKind === "") return badRequest(capability, "scope_kind is required");
    if (!scopeKinds.has(scopeKind)) {
      return badRequest(capability, `unsupported scope_kind "${text(body.scope_kind)}"`);
    }
  }
  const kinds: string[] = [];
  for (const raw of Array.isArray(body.finding_kinds) ? body.finding_kinds : []) {
    const kind = text(raw).toLowerCase();
    if (kind === "") continue;
    if (!allowedFindingKinds.has(kind)) {
      return badRequest(capability, `unsupported finding_kind "${kind}"`);
    }
    if (!kinds.includes(kind)) kinds.push(kind);
  }
  kinds.sort();
  const scopeId = text(body.scope_id);
  const accountId = text(body.account_id);
  const region = text(body.region);
  const arn = text(body.arn) || text(body.resource_id);
  if (scopeId === "" && accountId === "") {
    return badRequest(capability, "scope_id or account_id is required");
  }
  if (accountId !== "" && !/^[0-9]{12}$/.test(accountId)) {
    return badRequest(capability, "account_id must be a 12-digit AWS account ID");
  }
  if (region !== "" && !/^[a-z0-9-]+$/.test(region)) {
    return badRequest(
      capability,
      "region must contain only lowercase letters, digits, and hyphens",
    );
  }
  const rawLimit = typeof body.limit === "number" ? body.limit : 0;
  const rawOffset = typeof body.offset === "number" ? body.offset : 0;
  const window: DemoReplatformingWindow = {
    accountId,
    findingKinds: kinds.length > 0 ? kinds : REPLATFORMING_FINDING_KINDS,
    limit: rawLimit === 0 ? 100 : Math.min(rawLimit, 500),
    offset: Math.max(0, rawOffset),
    region,
    scopeId,
  };
  const matched = findings.filter(
    (row) =>
      (scopeId === "" || row.scopeId === scopeId) &&
      (accountId === "" || row.accountId === accountId) &&
      (region === "" || row.region === region) &&
      (arn === "" || row.arn === arn) &&
      window.findingKinds.includes(row.findingKind),
  );
  const page = matched.slice(window.offset, window.offset + window.limit);
  const data =
    capability === REPLATFORMING_CAPABILITIES.rollups
      ? rollupsWire(window, page, matched.length)
      : capability === REPLATFORMING_CAPABILITIES.plan
        ? planWire(window, scopeKind, page, matched.length)
        : ownershipWire(window, page, matched.length);
  return { capability, data, ok: true };
}

function selectorsResponse(
  params: URLSearchParams,
  findings: readonly DemoReplatformingFinding[],
): ReplatformingWireOutcome {
  const capability = REPLATFORMING_CAPABILITIES.selectors;
  const limit = queryInt(params.get("limit"), 100, 1, 200);
  if (limit === null) {
    return envelopeError(capability, "limit must be an integer between 1 and 200");
  }
  const offset = queryInt(params.get("offset"), 0, 0, 10000);
  if (offset === null) {
    return envelopeError(capability, "offset must be an integer between 0 and 10000");
  }
  const all = DEMO_REPLATFORMING_SCOPES.map((scope) => ({
    account_id: scope.accountId,
    finding_count: findings.filter((row) => row.scopeId === scope.scopeId).length,
    label: `${scope.service} in ${scope.region} (account ...${scope.accountId.slice(-4)})`,
    region: scope.region,
    scope_id: scope.scopeId,
    service: scope.service,
  }));
  const scopes = all.slice(offset, offset + limit);
  const truncated = offset + scopes.length < all.length;
  return {
    capability,
    data: {
      count: scopes.length,
      empty_scope_count: scopes.filter((scope) => scope.finding_count === 0).length,
      finding_kinds: REPLATFORMING_FINDING_KINDS,
      limit,
      offset,
      page_sizes: [25, 50, 100, 200],
      readiness:
        scopes.length === 0
          ? {
              detail: "No active AWS collector scopes are available for replatforming review.",
              next_action:
                "Run or repair the AWS runtime collector, then wait for its scope generation to become active.",
              state: "collector_evidence_absent",
            }
          : {
              detail: `${scopes.length} active AWS collector scope(s) are available.`,
              next_action: "Choose an account, region, or source scope to review a bounded plan.",
              state: "ready",
            },
      scopes,
      supported_scope_kinds: ["account", "region", "service"],
      truncated,
      ...(truncated && scopes.length > 0 ? { next_offset: offset + scopes.length } : {}),
    },
    ok: true,
  };
}

function envelopeError(capability: string, detail: string): ReplatformingWireOutcome {
  return {
    capability,
    code: "invalid_argument",
    detail,
    ok: false,
    shape: "envelope",
    status: 400,
  };
}

function queryInt(raw: string | null, fallback: number, min: number, max: number): number | null {
  const trimmed = raw?.trim() ?? "";
  if (trimmed === "") return fallback;
  if (!/^-?[0-9]+$/.test(trimmed)) return null;
  const value = Number(trimmed);
  return value >= min && value <= max ? value : null;
}

// goJSONKind names a JSON value the way encoding/json's UnmarshalTypeError does.
function goJSONKind(value: unknown): string {
  if (typeof value === "number") return `number ${value}`;
  if (typeof value === "boolean") return "bool";
  if (Array.isArray(value)) return "array";
  return typeof value === "string" ? "string" : "object";
}

function text(value: unknown): string {
  return typeof value === "string" ? value.trim() : "";
}
