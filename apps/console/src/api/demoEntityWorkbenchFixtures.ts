// api/demoEntityWorkbenchFixtures.ts
// Wire-faithful doubles for the /explorer companion tabs (#12816). Demo mode
// (demoRouter.ts, loaded by dynamic import) and the Playwright mock API
// (e2e/mockApiEntityWorkbench.ts) serve the same synthetic fixtures, ported
// from go/internal/query/entity:
//   - POST /api/v0/entities/resolve: resolve_page.go limit clamp (<=0 -> 10,
//     >100 -> 100), offset bounds 0..199 with Go's 400 messages, the
//     name-first 3-character rule, the graph-only-type repo_id rule, the
//     200-row resolve window, next_offset, truncated, and
//     pagination.OffsetLowerBound metadata. Matching is exact name or id.
//   - GET /api/v0/entities/{entity_id}/context: context_limits.go 50-row
//     relationship cut with the pre-cut relationship_count, truncated, and
//     relationships_complete=false for an upstream-bounded content read.
// Every name and id here is synthetic.

export type EntityWorkbenchDoubleResult =
  | { readonly status: 200; readonly capability: string; readonly data: unknown }
  | {
      readonly status: 400 | 404;
      readonly capability: string;
      readonly code: string;
      readonly message: string;
    };

const RESOLVE_CAPABILITY = "code_search.fuzzy_symbol";
const CONTEXT_CAPABILITY = "code_search.fuzzy_symbol";
const DEFAULT_LIMIT = 10;
const MAX_LIMIT = 100;
const WINDOW_ROWS = 200;
const MAX_OFFSET = WINDOW_ROWS - 1;
const RELATIONSHIP_CAP = 50;
const NAME_FIRST_MIN = 3;
const K8S_SCAN_TRUNCATED = "k8s_resource_candidate_scan_truncated_at_5000";

export const ENTITY_CONTEXT_PATH = /^\/api\/v0\/entities\/([^/]+)\/context$/;

// Go answers 400 for these graph-only types without a repo_id
// (content_types.go globalGraphOnlyEntityTypes). The double does not mirror
// Go's full type registry: any other non-empty type is accepted and filters
// rows by label, so it never invents a 400 Go would not send.
const GLOBAL_GRAPH_ONLY_TYPES: ReadonlySet<string> = new Set(["directory", "file", "repository"]);

interface FixtureEntity {
  readonly end_line?: number;
  readonly file_path?: string;
  readonly id: string;
  readonly kind: string;
  readonly labels: readonly string[];
  readonly language?: string;
  readonly name: string;
  readonly repo_id?: string;
  readonly repo_name?: string;
  readonly start_line?: number;
}

const WORKLOADS: readonly FixtureEntity[] = [
  "checkout-service",
  "payments-api",
  "ledger-service",
].map((name) => ({
  id: `workload:${name}`,
  kind: "workload",
  labels: ["Workload"],
  name,
  repo_id: `repository:${name}`,
  repo_name: name,
}));

// handleRequest is defined in 34 synthetic repositories so the Matches tab
// pages 10 rows at a time over four pages.
export const DEMO_SHARED_SYMBOL = "handleRequest";
export const DEMO_SHARED_SYMBOL_COUNT = 34;

const SHARED_SYMBOLS: readonly FixtureEntity[] = Array.from(
  { length: DEMO_SHARED_SYMBOL_COUNT },
  (_, index) => {
    const seq = String(index + 1).padStart(2, "0");
    return {
      end_line: 40 + index,
      file_path: `internal/http/handler_${seq}.go`,
      id: `content-entity:demo-handle-request-${seq}`,
      kind: "entity",
      labels: ["Function"],
      language: "go",
      name: DEMO_SHARED_SYMBOL,
      repo_id: `repository:demo-svc-${seq}`,
      repo_name: `demo-svc-${seq}`,
      start_line: 12 + index,
    };
  },
);

const ENTITIES: readonly FixtureEntity[] = [...WORKLOADS, ...SHARED_SYMBOLS];

export function demoEntityResolve(body: unknown): EntityWorkbenchDoubleResult {
  const req = objectValue(body);
  const name = typeof req.name === "string" ? req.name.trim() : "";
  if (name === "") return bad(RESOLVE_CAPABILITY, "name is required");
  const type = typeof req.type === "string" ? req.type.trim().toLowerCase() : "";
  const repoId = typeof req.repo_id === "string" ? req.repo_id.trim() : "";
  if (repoId === "" && type === "" && [...name].length < NAME_FIRST_MIN) {
    return bad(RESOLVE_CAPABILITY, "name-first lookup requires a name of at least 3 characters");
  }
  if (repoId === "" && GLOBAL_GRAPH_ONLY_TYPES.has(type)) {
    return bad(RESOLVE_CAPABILITY, `global entity type "${type}" requires repo_id`);
  }
  const offset = integerValue(req.offset, 0);
  if (offset < 0) return bad(RESOLVE_CAPABILITY, "offset must be >= 0");
  if (offset > MAX_OFFSET) return bad(RESOLVE_CAPABILITY, `offset must be <= ${MAX_OFFSET}`);
  const rawLimit = integerValue(req.limit, 0);
  const limit = rawLimit <= 0 ? DEFAULT_LIMIT : Math.min(rawLimit, MAX_LIMIT);

  const needle = name.toLowerCase();
  const matches = ENTITIES.filter(
    (entity) =>
      (entity.name.toLowerCase() === needle || entity.id.toLowerCase() === needle) &&
      (type === "" || entity.labels.some((label) => label.toLowerCase() === type)) &&
      (repoId === "" || entity.repo_id === repoId),
  );
  // Go reads at most offset+limit (clipped to the 200-row window) plus one
  // probe row, then slices the page out of that window.
  const fetchWindow = Math.min(offset + limit, WINDOW_ROWS);
  const window = matches.slice(0, fetchWindow + 1);
  const pageLimit = Math.min(limit, WINDOW_ROWS - offset);
  const rest = offset >= window.length ? [] : window.slice(offset);
  const truncated = rest.length > pageLimit;
  const page = (truncated ? rest.slice(0, pageLimit) : rest).map(wireEntity);
  return {
    status: 200,
    capability: RESOLVE_CAPABILITY,
    data: resolvedEntityResponse(page, limit, offset, truncated),
  };
}

function resolvedEntityResponse(
  entities: readonly Record<string, unknown>[],
  limit: number,
  offset: number,
  truncated: boolean,
): Record<string, unknown> {
  const returned = entities.length;
  const canContinue = truncated && returned > 0 && offset + returned <= MAX_OFFSET;
  let totalCount = 0;
  let accuracy: "exact" | "lower_bound" = "lower_bound";
  if (truncated && returned > 0) {
    totalCount = offset + returned + 1;
  } else if (!truncated && (offset === 0 || returned > 0)) {
    totalCount = offset + returned;
    accuracy = "exact";
  }
  const pagination: Record<string, unknown> = {
    mode: "offset",
    returned,
    limit,
    total_count: totalCount,
    total_count_accuracy: accuracy,
    total_pages: limit > 0 && totalCount > 0 ? Math.ceil(totalCount / limit) : 0,
    current_page: limit > 0 ? Math.floor(offset / limit) + 1 : 0,
    has_more: truncated,
  };
  if (canContinue) pagination.next_args = { offset: offset + returned };
  return {
    entities,
    count: returned,
    limit,
    offset,
    next_offset: canContinue ? offset + returned : null,
    pagination,
    truncated,
  };
}

function wireEntity(entity: FixtureEntity): Record<string, unknown> {
  const row: Record<string, unknown> = {
    id: entity.id,
    labels: [...entity.labels],
    name: entity.name,
    kind: entity.kind,
  };
  if (entity.repo_id) row.repo_id = entity.repo_id;
  if (entity.repo_name) row.repo_name = entity.repo_name;
  if (entity.kind === "workload") {
    row.next_selector = { argument: "type", value: "workload" };
  } else {
    row.entity_id = entity.id;
    row.file_path = entity.file_path ?? "";
    row.language = entity.language ?? "";
    row.start_line = entity.start_line ?? 0;
    row.end_line = entity.end_line ?? 0;
    row.next_selector = { argument: "entity_id", value: entity.id };
  }
  return row;
}

// The checkout-service workload carries 64 outgoing graph relationships so
// the Context tab shows Go's 50-row cut with the exact pre-cut total.
const CHECKOUT_RELATIONSHIP_COUNT = 64;

export function demoEntityContext(entityId: string): EntityWorkbenchDoubleResult {
  const entity = ENTITIES.find((candidate) => candidate.id === entityId);
  if (!entity) {
    return {
      status: 404,
      capability: CONTEXT_CAPABILITY,
      code: "not_found",
      message: "entity not found",
    };
  }
  if (entity.kind === "workload") {
    const total = entity.name === "checkout-service" ? CHECKOUT_RELATIONSHIP_COUNT : 3;
    const rows = Array.from({ length: total }, (_, index) => {
      const seq = String(index + 1).padStart(3, "0");
      return {
        type: index % 2 === 0 ? "DEPENDS_ON" : "USES",
        target_name: `demo-dependency-${seq}`,
        target_id: `cloud-resource:demo-dependency-${seq}`,
      };
    });
    // Go sorts deterministically only when the list exceeds the cap.
    const relationships = total > RELATIONSHIP_CAP ? [...rows].sort(relationshipRowLess) : rows;
    const response: Record<string, unknown> = {
      id: entity.id,
      labels: [...entity.labels],
      name: entity.name,
      file_path: "",
      repo_id: entity.repo_id ?? "",
      repo_name: entity.repo_name ?? "",
      language: "",
      start_line: 0,
      end_line: 0,
      relationships: relationships.slice(0, RELATIONSHIP_CAP),
    };
    response.result_limits = resultLimits(entityId, total, total > RELATIONSHIP_CAP);
    response.partial_reasons = [];
    return { status: 200, capability: CONTEXT_CAPABILITY, data: response };
  }
  // Content-backed code entity: incoming callers carry source_* plus reason;
  // the first definition's candidate scan hit its own bound upstream.
  const seq = entity.id.slice(-2);
  const upstreamBounded = seq === "01";
  const relationships = [
    {
      type: "CALLS",
      source_name: "serveHTTP",
      source_id: `content-entity:demo-serve-http-${seq}`,
      reason: "call_expression",
    },
    {
      type: "CALLS",
      source_name: "routeRequest",
      source_id: `content-entity:demo-route-request-${seq}`,
      reason: "call_expression",
    },
    {
      type: "REFERENCES",
      source_name: "registerRoutes",
      source_id: `content-entity:demo-register-routes-${seq}`,
      reason: "function_reference",
    },
  ];
  const response: Record<string, unknown> = {
    id: entity.id,
    entity_id: entity.id,
    labels: [...entity.labels],
    name: entity.name,
    file_path: entity.file_path ?? "",
    repo_id: entity.repo_id ?? "",
    repo_name: entity.repo_name ?? "",
    language: entity.language ?? "",
    start_line: entity.start_line ?? 0,
    end_line: entity.end_line ?? 0,
    metadata: {},
    relationships,
  };
  if (upstreamBounded) {
    response.relationships_complete = false;
    response.relationships_truncation_reason = K8S_SCAN_TRUNCATED;
  }
  response.result_limits = resultLimits(entityId, relationships.length, upstreamBounded);
  response.partial_reasons = [];
  return { status: 200, capability: CONTEXT_CAPABILITY, data: response };
}

function resultLimits(
  entityId: string,
  total: number,
  truncated: boolean,
): Record<string, unknown> {
  return {
    limit: RELATIONSHIP_CAP,
    ordering: "deterministic",
    relationship_count: total,
    truncated,
    drilldown_basis: "target_id",
    drilldown_tool: "get_relationship_evidence",
    context_path: `/api/v0/entities/${entityId}/context`,
  };
}

function relationshipRowLess(
  left: Readonly<Record<string, string>>,
  right: Readonly<Record<string, string>>,
): number {
  for (const key of ["type", "source_id", "source_name", "target_id", "target_name", "reason"]) {
    const a = left[key] ?? "";
    const b = right[key] ?? "";
    if (a !== b) return a < b ? -1 : 1;
  }
  return 0;
}

function bad(capability: string, message: string): EntityWorkbenchDoubleResult {
  return { status: 400, capability, code: "invalid_argument", message };
}

function objectValue(value: unknown): Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : {};
}

function integerValue(value: unknown, fallback: number): number {
  return typeof value === "number" && Number.isInteger(value) ? value : fallback;
}
