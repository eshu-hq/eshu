// api/demoRelationshipsWorkbench.ts
// Wire-faithful responder for POST /api/v0/relationships/catalog and
// POST /api/v0/relationships/edges (#12817), shared by the demo router
// (dynamic import) and the Playwright E2E mock.
// Mirrors go/internal/query/relationships_catalog.go,
// go/internal/query/infra_ecosystem_overview.go, and
// go/internal/query/pagination/edge_cursor.go.

import {
  CANONICAL_SOURCE_TOOL_SET,
  CANONICAL_VERB_BY_UPPER,
  DEMO_RELATIONSHIP_VERBS,
  demoEdgesForVerb,
  type DemoRelationshipEdgeRow,
} from "./demoRelationshipsWorkbenchData";
import type { CanonicalRelationshipVerb } from "./relationshipVocabulary";

const CATALOG_DEFAULT_LIMIT = 100;
const CATALOG_MAX_LIMIT = 200;
const CATALOG_MAX_OFFSET = 10000;
const EDGES_DEFAULT_LIMIT = 50;
const EDGES_MAX_LIMIT = 200;
const CURSOR_VERSION = 1;
const CURSOR_MAX_LEN = 4096;

const INVALID_CURSOR_MSG =
  "cursor is invalid or does not match query filters; restart paging without it";

const CATALOG_ALLOWED_FIELDS: ReadonlySet<string> = new Set(["limit", "offset"]);
const EDGES_ALLOWED_FIELDS: ReadonlySet<string> = new Set([
  "verb",
  "source_tool",
  "limit",
  "cursor",
]);
const CURSOR_ALLOWED_FIELDS: ReadonlySet<string> = new Set([
  "v",
  "verb",
  "source_tool",
  "source_label",
  "source_key",
  "source_null",
  "target_key",
]);

export type RelationshipsDoubleResult =
  | { readonly status: 200; readonly capability: string; readonly data: unknown }
  | {
      readonly status: 400;
      readonly capability: string;
      readonly code: string;
      readonly message: string;
    };

export function isRelationshipsWorkbenchPath(path: string): boolean {
  return path === "/api/v0/relationships/catalog" || path === "/api/v0/relationships/edges";
}

export function relationshipsWorkbenchResponse(
  path: string,
  body: unknown,
): RelationshipsDoubleResult | null {
  if (path === "/api/v0/relationships/catalog") {
    return handleCatalogRequest(body);
  }
  if (path === "/api/v0/relationships/edges") {
    return handleEdgesRequest(body);
  }
  return null;
}

function ok(capability: string, data: unknown): RelationshipsDoubleResult {
  return { status: 200, capability, data };
}

function bad(capability: string, message: string): RelationshipsDoubleResult {
  return { status: 400, capability, code: "invalid_argument", message };
}

function parseBodyObject(
  body: unknown,
  allowedFields: ReadonlySet<string>,
  requireBody: boolean,
):
  | { readonly ok: true; readonly req: Readonly<Record<string, unknown>> }
  | { readonly ok: false; readonly message: string } {
  if (body === undefined || body === null) {
    if (requireBody) {
      return { ok: false, message: "invalid JSON: EOF" };
    }
    return { ok: true, req: {} };
  }
  if (typeof body !== "object" || Array.isArray(body)) {
    const kind = Array.isArray(body) ? "array" : typeof body;
    return { ok: false, message: `invalid JSON: json: cannot unmarshal ${kind} into Go value` };
  }
  const req = body as Readonly<Record<string, unknown>>;
  for (const key of Object.keys(req)) {
    if (!allowedFields.has(key)) {
      return { ok: false, message: `invalid JSON: json: unknown field "${key}"` };
    }
  }
  return { ok: true, req };
}

function handleCatalogRequest(body: unknown): RelationshipsDoubleResult {
  const capability = "platform_impact.relationships_catalog";
  const parsed = parseBodyObject(body, CATALOG_ALLOWED_FIELDS, false);
  if (!parsed.ok) return bad(capability, parsed.message);
  const { req } = parsed;

  let limit = CATALOG_DEFAULT_LIMIT;
  if (req.limit !== undefined && req.limit !== null) {
    if (typeof req.limit !== "number" || !Number.isInteger(req.limit)) {
      return bad(
        capability,
        `invalid JSON: json: cannot unmarshal ${typeof req.limit} ${JSON.stringify(req.limit)} into Go struct field .limit of type int`,
      );
    }
    if (req.limit < 1 || req.limit > CATALOG_MAX_LIMIT) {
      return bad(capability, `limit must be between 1 and ${CATALOG_MAX_LIMIT}`);
    }
    limit = req.limit;
  }

  let offset = 0;
  if (req.offset !== undefined && req.offset !== null) {
    if (typeof req.offset !== "number" || !Number.isInteger(req.offset)) {
      return bad(
        capability,
        `invalid JSON: json: cannot unmarshal ${typeof req.offset} ${JSON.stringify(req.offset)} into Go struct field .offset of type int`,
      );
    }
    if (req.offset < 0 || req.offset > CATALOG_MAX_OFFSET) {
      return bad(capability, `offset must be between 0 and ${CATALOG_MAX_OFFSET}`);
    }
    offset = req.offset;
  }

  const tiles = DEMO_RELATIONSHIP_VERBS.map((entry) => ({
    verb: entry.verb,
    layer: entry.layer,
    count: entry.defaultCount,
    evidence: entry.evidence,
    detail: entry.detail,
    ...(entry.defaultSourceTools ? { source_tools: { ...entry.defaultSourceTools } } : {}),
  }));

  const totalEdges = tiles.reduce((sum, tile) => sum + tile.count, 0);
  const layers = new Set(tiles.map((tile) => tile.layer));
  const totalVerbs = tiles.length;
  const paged =
    offset < totalVerbs ? tiles.slice(offset, Math.min(offset + limit, totalVerbs)) : [];
  const truncated = offset + paged.length < totalVerbs;
  const canAdvance = truncated && paged.length > 0 && offset + paged.length <= CATALOG_MAX_OFFSET;
  const nextOffset = canAdvance ? offset + paged.length : undefined;

  const totalPages = totalVerbs > 0 ? Math.ceil(totalVerbs / limit) : 0;
  const currentPage = Math.floor(offset / limit) + 1;

  const pagination: Record<string, unknown> = {
    mode: "offset",
    returned: paged.length,
    limit,
    total_count: totalVerbs,
    total_count_accuracy: "exact",
    total_pages: totalPages,
    current_page: currentPage,
    has_more: truncated,
  };
  if (nextOffset !== undefined) {
    pagination.next_args = { offset: nextOffset };
  }

  const resp: Record<string, unknown> = {
    verbs: paged,
    count: paged.length,
    verb_count: totalVerbs,
    total_edges: totalEdges,
    layer_count: layers.size,
    limit,
    offset,
    truncated,
    pagination,
  };
  if (nextOffset !== undefined) {
    resp.next_offset = nextOffset;
  }

  return ok(capability, resp);
}

interface DecodedEdgeCursor {
  readonly verb: string;
  readonly sourceTool: string;
  readonly sourceLabel: string;
  readonly sourceKey: string;
  readonly sourceNull: boolean;
  readonly targetKey: string;
}

function encodeBase64Url(text: string): string {
  const bytes = new TextEncoder().encode(text);
  let binary = "";
  for (const b of bytes) binary += String.fromCharCode(b);
  return btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/g, "");
}

function decodeBase64Url(token: string): string | null {
  if (!/^[A-Za-z0-9_-]+$/.test(token)) return null;
  const padded = token + "=".repeat((4 - (token.length % 4)) % 4);
  const b64 = padded.replace(/-/g, "+").replace(/_/g, "/");
  try {
    const binary = atob(b64);
    const bytes = new Uint8Array(binary.length);
    for (let i = 0; i < binary.length; i += 1) bytes[i] = binary.charCodeAt(i);
    return new TextDecoder().decode(bytes);
  } catch {
    return null;
  }
}

function encodeEdgeCursor(cursor: DecodedEdgeCursor): string {
  const payload: Record<string, unknown> = {
    v: CURSOR_VERSION,
    verb: cursor.verb,
    ...(cursor.sourceTool ? { source_tool: cursor.sourceTool } : {}),
    source_label: cursor.sourceLabel,
    source_key: cursor.sourceKey,
    ...(cursor.sourceNull ? { source_null: true } : {}),
    target_key: cursor.targetKey,
  };
  return encodeBase64Url(JSON.stringify(payload));
}

function decodeEdgeCursor(
  token: string,
  entry: CanonicalRelationshipVerb,
  tool: string,
): DecodedEdgeCursor | null {
  if (token === "" || token.trim() !== token || token.length > CURSOR_MAX_LEN) return null;
  const raw = decodeBase64Url(token);
  if (raw === null) return null;
  const trimmed = raw.trim();
  if (trimmed === "" || trimmed === "{}") return null;

  let parsed: unknown;
  try {
    parsed = JSON.parse(trimmed);
  } catch {
    return null;
  }
  if (parsed === null || typeof parsed !== "object" || Array.isArray(parsed)) return null;
  const obj = parsed as Readonly<Record<string, unknown>>;
  for (const key of Object.keys(obj)) {
    if (!CURSOR_ALLOWED_FIELDS.has(key)) return null;
  }

  const version = obj.v;
  const verb = obj.verb;
  const sourceTool = obj.source_tool === undefined ? "" : obj.source_tool;
  const sourceLabel = obj.source_label;
  const sourceKey = obj.source_key;
  const sourceNull = obj.source_null === undefined ? false : obj.source_null;
  const targetKey = obj.target_key;

  if (
    version !== CURSOR_VERSION ||
    verb !== entry.verb ||
    typeof sourceTool !== "string" ||
    sourceTool !== tool ||
    typeof sourceLabel !== "string" ||
    !entry.sourceLabels.includes(sourceLabel) ||
    typeof sourceKey !== "string" ||
    typeof targetKey !== "string" ||
    typeof sourceNull !== "boolean" ||
    (sourceNull && sourceKey !== "") ||
    (!sourceNull && sourceKey === "" && targetKey === "")
  ) {
    return null;
  }

  return { verb, sourceTool, sourceLabel, sourceKey, sourceNull, targetKey };
}

function isAfterCursor(row: DemoRelationshipEdgeRow, cursor: DecodedEdgeCursor): boolean {
  if (row.sourceLabel !== cursor.sourceLabel) {
    return row.sourceLabel > cursor.sourceLabel;
  }
  if (row.sourceKey !== cursor.sourceKey) {
    return row.sourceKey > cursor.sourceKey;
  }
  return row.targetKey > cursor.targetKey;
}

function handleEdgesRequest(body: unknown): RelationshipsDoubleResult {
  const capability = "platform_impact.relationships_catalog";
  const parsed = parseBodyObject(body, EDGES_ALLOWED_FIELDS, true);
  if (!parsed.ok) return bad(capability, parsed.message);
  const { req } = parsed;

  if (req.verb !== undefined && req.verb !== null && typeof req.verb !== "string") {
    return bad(
      capability,
      `invalid JSON: json: cannot unmarshal ${typeof req.verb} into Go struct field .verb of type string`,
    );
  }
  const verbInput = typeof req.verb === "string" ? req.verb.trim().toUpperCase() : "";
  if (verbInput === "") {
    return bad(capability, "verb is required");
  }
  const entry = CANONICAL_VERB_BY_UPPER.get(verbInput);
  if (!entry) {
    return bad(capability, "unknown relationship verb");
  }

  if (
    req.source_tool !== undefined &&
    req.source_tool !== null &&
    typeof req.source_tool !== "string"
  ) {
    return bad(
      capability,
      `invalid JSON: json: cannot unmarshal ${typeof req.source_tool} into Go struct field .source_tool of type string`,
    );
  }
  const tool = typeof req.source_tool === "string" ? req.source_tool.trim().toLowerCase() : "";
  if (tool !== "" && !CANONICAL_SOURCE_TOOL_SET.has(tool)) {
    return bad(capability, "unknown source_tool");
  }

  let limit = EDGES_DEFAULT_LIMIT;
  if (req.limit !== undefined && req.limit !== null) {
    if (typeof req.limit !== "number" || !Number.isInteger(req.limit)) {
      return bad(
        capability,
        `invalid JSON: json: cannot unmarshal ${typeof req.limit} ${JSON.stringify(req.limit)} into Go struct field .limit of type int`,
      );
    }
    limit = Math.max(1, Math.min(EDGES_MAX_LIMIT, req.limit));
  }

  let cursor: DecodedEdgeCursor | null = null;
  if (req.cursor !== undefined && req.cursor !== null) {
    if (typeof req.cursor !== "string") {
      return bad(
        capability,
        `invalid JSON: json: cannot unmarshal ${typeof req.cursor} into Go struct field .cursor of type string`,
      );
    }
    cursor = decodeEdgeCursor(req.cursor, entry, tool);
    if (!cursor) {
      return bad(capability, INVALID_CURSOR_MSG);
    }
  }

  const hasCursor = cursor !== null;
  let edges: DemoRelationshipEdgeRow[] = [];
  let truncated = false;
  let nextCursor = "";
  let exactEmpty = false;

  if (tool !== "" && !entry.carriesSourceTool) {
    exactEmpty = true;
  } else {
    const allEdges = demoEdgesForVerb(entry.verb).filter(
      (row) => tool === "" || row.source_tool === tool,
    );
    const remaining = cursor ? allEdges.filter((row) => isAfterCursor(row, cursor)) : allEdges;
    truncated = remaining.length > limit;
    edges = remaining.slice(0, limit);
    const last = edges[edges.length - 1];
    if (truncated && last) {
      nextCursor = encodeEdgeCursor({
        verb: entry.verb,
        sourceTool: tool,
        sourceLabel: last.sourceLabel,
        sourceKey: last.sourceKey,
        sourceNull: false,
        targetKey: last.targetKey,
      });
    }
  }

  const wireEdges = edges.map((row) => ({
    source_id: row.source_id,
    source_name: row.source_name,
    target_id: row.target_id,
    target_name: row.target_name,
    ...(row.evidence ? { evidence: row.evidence } : {}),
    ...(row.source_tool ? { source_tool: row.source_tool } : {}),
  }));

  const returned = wireEdges.length;
  const totalCount = exactEmpty
    ? 0
    : !hasCursor && !truncated
      ? returned
      : truncated
        ? returned + 1
        : returned;
  const totalCountAccuracy = exactEmpty || (!hasCursor && !truncated) ? "exact" : "lower_bound";
  const totalPages = totalCount > 0 ? Math.ceil(totalCount / limit) : 0;

  const pagination: Record<string, unknown> = {
    mode: "cursor",
    returned,
    limit,
    total_count: totalCount,
    total_count_accuracy: totalCountAccuracy,
    total_pages: totalPages,
    current_page: hasCursor ? 0 : 1,
    has_more: truncated,
  };
  if (truncated && nextCursor) {
    pagination.next_args = { cursor: nextCursor };
  }

  const resp: Record<string, unknown> = {
    verb: entry.verb,
    layer: entry.layer,
    evidence: entry.evidence,
    detail: entry.detail,
    edges: wireEdges,
    count: returned,
    truncated,
    has_more: truncated,
    limit,
    pagination,
  };
  if (truncated && nextCursor) {
    resp.next_cursor = nextCursor;
  }
  if (tool !== "") {
    resp.source_tool = tool;
  }

  return ok(capability, resp);
}

// demoRelationshipsResult formats the shared responder output into the shape
// expected by demoRouter.ts invalidOr(...) so demoRouter stays compact.
export function demoRelationshipsResult(
  path: string,
  body: unknown,
):
  | { readonly ok: true; readonly capability: string; readonly data: unknown }
  | { readonly ok: false; readonly capability: string; readonly detail: string }
  | null {
  const result = relationshipsWorkbenchResponse(path, body);
  if (result === null) return null;
  return result.status === 200
    ? { capability: result.capability, data: result.data, ok: true }
    : { capability: result.capability, detail: result.message, ok: false };
}
