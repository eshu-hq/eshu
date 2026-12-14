// api/demoNodesWorkbench.ts
// Wire-faithful responder for the /nodes workbench reads (#12818), shared by
// the demo router (dynamic import), the Playwright E2E mock, and the unit
// test client. It mirrors the Go contracts:
//   - GET /api/v0/graph/entities           (graph_entity_inventory.go)
//   - GET /api/v0/entities/{id}/context    (entity/context_handler.go)
// including the validation order and messages (`unsupported kind`, `limit
// must be an integer in [1, 200]`, `offset must be a non-negative integer`),
// the offset paging + `truncated`/`next_offset` last-page signals, and the
// 50-row relationship cap with its `result_limits` disclosure. Fixtures are
// synthetic. No imports, so e2e/ can load it directly.

export type NodesDoubleResult =
  | { readonly status: 200; readonly capability: string; readonly data: unknown }
  | {
      readonly status: 400 | 404;
      readonly capability: string;
      readonly code: string;
      readonly message: string;
    };

interface KindSpec {
  readonly kind: string;
  readonly label: string;
  readonly idPrefix: string;
  readonly count: number;
  readonly seeds: readonly string[];
  readonly account: (name: string) => string;
}

const CONTEXT_PATH = /^\/api\/v0\/entities\/([^/]+)\/context$/;
const INVENTORY_CAPABILITY = "platform_impact.context_overview";
const CONTEXT_CAPABILITY = "code_search.fuzzy_symbol";
const DEFAULT_LIMIT = 50;
const MAX_LIMIT = 200;
const RELATIONSHIP_CAP = 50;

// DEMO_NODE_KINDS follows graphEntityKinds display order and graph labels.
const DEMO_NODE_KINDS: readonly KindSpec[] = [
  {
    kind: "services",
    label: "Workload",
    idPrefix: "workload",
    count: 120,
    seeds: ["checkout-service", "payments-api", "ledger-service"],
    account: (name) => `repository:${name}`,
  },
  {
    kind: "repositories",
    label: "Repository",
    idPrefix: "repository",
    count: 64,
    seeds: ["checkout-service", "payments-api", "ledger-service", "lib-common"],
    account: () => "",
  },
  {
    kind: "libraries",
    label: "Module",
    idPrefix: "module",
    count: 31,
    seeds: ["lib-common"],
    account: () => "",
  },
  {
    kind: "container_images",
    label: "ContainerImage",
    idPrefix: "image",
    count: 45,
    seeds: ["checkout-service-image"],
    account: () => "",
  },
  {
    kind: "environments",
    label: "Environment",
    idPrefix: "environment",
    count: 6,
    seeds: ["prod-us-east-1", "staging-us-east-1"],
    account: () => "",
  },
  {
    kind: "cloud_resources",
    label: "CloudResource",
    idPrefix: "cloud",
    count: 230,
    seeds: ["checkout-task-role", "ledger-db"],
    account: () => "acct-demo-001",
  },
  {
    kind: "identity_iam",
    label: "ExternalPrincipal",
    idPrefix: "principal",
    count: 18,
    seeds: ["role/demo-deployer"],
    account: () => "acct-demo-002",
  },
  {
    kind: "networking",
    label: "SecurityGroupRule",
    idPrefix: "sgrule",
    count: 22,
    seeds: ["allow-https-ingress"],
    account: () => "",
  },
];

interface DemoEntity {
  readonly id: string;
  readonly name: string;
  readonly kind: string;
  readonly account: string;
  readonly label: string;
}

const entityCache = new Map<string, readonly DemoEntity[]>();

function entitiesOf(spec: KindSpec): readonly DemoEntity[] {
  const cached = entityCache.get(spec.kind);
  if (cached) return cached;
  const names = [...spec.seeds];
  for (let i = 1; names.length < spec.count; i += 1) {
    names.push(`${spec.idPrefix}-${String(i).padStart(3, "0")}`);
  }
  const rows = names
    .sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))
    .map((name) => ({
      id: `${spec.idPrefix}:${name}`,
      name,
      kind: spec.kind,
      account: spec.account(name),
      label: spec.label,
    }));
  entityCache.set(spec.kind, rows);
  return rows;
}

// isNodesWorkbenchPath is the cheap guard the routers test before importing
// this module.
export function isNodesWorkbenchPath(path: string): boolean {
  return path === "/api/v0/graph/entities" || CONTEXT_PATH.test(path);
}

function bad(capability: string, message: string, status: 400 | 404 = 400): NodesDoubleResult {
  return { status, capability, code: status === 404 ? "not_found" : "invalid_argument", message };
}

// readInt mirrors ParseBoundedLimit / ParseOffset: blank -> fallback; a
// non-integer or out-of-range value -> the Go 400 message.
function readInt(
  params: URLSearchParams,
  name: string,
  fallback: number,
  min: number,
  max: number | null,
  message: string,
): number | string {
  const raw = (params.get(name) ?? "").trim();
  if (raw === "") return fallback;
  const value = Number(raw);
  if (!/^[+-]?\d+$/.test(raw) || !Number.isInteger(value) || value < min) return message;
  if (max !== null && value > max) return message;
  return value;
}

// offsetLowerBound ports pagination.OffsetLowerBound
// (go/internal/query/pagination/pagination.go) branch for branch, so the demo
// and Playwright doubles emit the same pagination block the Go route does.
function offsetLowerBound(
  returned: number,
  limit: number,
  offset: number,
  hasMore: boolean,
): Record<string, unknown> {
  let totalCount: number;
  let accuracy: "exact" | "lower_bound";
  let nextArgs: { offset: number } | null = null;
  if (hasMore && returned > 0) {
    totalCount = offset + returned + 1;
    accuracy = "lower_bound";
    nextArgs = { offset: offset + returned };
  } else if (hasMore) {
    totalCount = 0;
    accuracy = "lower_bound";
  } else if (offset === 0 || returned > 0) {
    totalCount = offset + returned;
    accuracy = "exact";
  } else {
    totalCount = 0;
    accuracy = "lower_bound";
  }
  return {
    mode: "offset",
    returned,
    limit,
    total_count: totalCount,
    total_count_accuracy: accuracy,
    total_pages: limit <= 0 || totalCount <= 0 ? 0 : Math.ceil(totalCount / limit),
    current_page: limit <= 0 ? 0 : Math.floor(offset / limit) + 1,
    has_more: hasMore,
    ...(nextArgs !== null ? { next_args: nextArgs } : {}),
  };
}

function inventoryResponse(params: URLSearchParams): NodesDoubleResult {
  const kindKey = (params.get("kind") ?? "").trim();
  const selected = kindKey === "" ? null : DEMO_NODE_KINDS.find((spec) => spec.kind === kindKey);
  if (selected === undefined) return bad(INVENTORY_CAPABILITY, "unsupported kind");
  const limit = readInt(
    params,
    "limit",
    DEFAULT_LIMIT,
    1,
    MAX_LIMIT,
    `limit must be an integer in [1, ${MAX_LIMIT}]`,
  );
  if (typeof limit === "string") return bad(INVENTORY_CAPABILITY, limit);
  const offset = readInt(params, "offset", 0, 0, null, "offset must be a non-negative integer");
  if (typeof offset === "string") return bad(INVENTORY_CAPABILITY, offset);
  const search = (params.get("q") ?? "").trim().toLowerCase();

  const kinds = DEMO_NODE_KINDS.map((spec) => ({
    kind: spec.kind,
    label: spec.label,
    count: spec.count,
  }));
  const total = kinds.reduce((sum, row) => sum + row.count, 0);
  let entities: readonly Record<string, string>[] = [];
  let truncated = false;
  if (selected !== null) {
    const matches = entitiesOf(selected).filter(
      (row) => search === "" || row.name.toLowerCase().includes(search),
    );
    const window = matches.slice(offset, offset + limit);
    truncated = offset + window.length < matches.length;
    entities = window.map((row) => ({
      id: row.id,
      name: row.name,
      kind: row.kind,
      account: row.account,
    }));
  }
  const nextOffset = truncated && entities.length > 0 ? offset + entities.length : null;
  const data: Record<string, unknown> = {
    kinds,
    total,
    entities,
    count: entities.length,
    limit,
    offset,
    truncated,
    next_offset: nextOffset,
    pagination: offsetLowerBound(entities.length, limit, offset, truncated),
  };
  if (selected !== null) data["kind"] = selected.kind;
  return { status: 200, capability: INVENTORY_CAPABILITY, data };
}

function findEntity(id: string): DemoEntity | null {
  for (const spec of DEMO_NODE_KINDS) {
    const hit = entitiesOf(spec).find((row) => row.id === id);
    if (hit) return hit;
  }
  return null;
}

// DEMO_BUSY_NODE_ID names the one fixture entity whose outgoing relationship
// fan-out exceeds the 50-row cap, so the truncation disclosure is exercised.
export const DEMO_BUSY_NODE_ID = "workload:checkout-service";
const BUSY_RELATIONSHIP_COUNT = 63;

function relationshipsFor(entity: DemoEntity): readonly Record<string, string>[] {
  const count = entity.id === DEMO_BUSY_NODE_ID ? BUSY_RELATIONSHIP_COUNT : 3;
  const rows: Record<string, string>[] = [];
  for (let i = 1; i <= count; i += 1) {
    if (i === 1 && entity.id !== DEMO_BUSY_NODE_ID && entity.kind === "services") {
      // Mirrors Go content-backed incoming rows (content_k8s.go:128-133).
      const sourceName = `${entity.name}-ingress`;
      rows.push({
        type: "SELECTS",
        source_name: sourceName,
        source_id: `k8s-service:${sourceName}`,
      });
      continue;
    }
    const targetName = `${entity.name}-dep-${String(i).padStart(3, "0")}`;
    rows.push({
      type: i % 2 === 0 ? "DEPENDS_ON" : "DEPLOYS_FROM",
      target_name: targetName,
      target_id: `cloud:${targetName}`,
    });
  }
  // Matches Go context_limits.go deterministic ordering.
  const key = (r: Record<string, string>): string =>
    `${r["type"] ?? ""}\0${r["target_id"] ?? ""}\0${r["target_name"] ?? ""}\0${r["source_id"] ?? ""}\0${r["source_name"] ?? ""}`;
  return rows.sort((a, b) => (key(a) < key(b) ? -1 : key(a) > key(b) ? 1 : 0));
}

function contextResponse(rawId: string): NodesDoubleResult {
  let id = rawId;
  try {
    id = decodeURIComponent(rawId);
  } catch {
    return bad(CONTEXT_CAPABILITY, "entity not found", 404);
  }
  const entity = findEntity(id);
  if (entity === null) return bad(CONTEXT_CAPABILITY, "entity not found", 404);
  const all = relationshipsFor(entity);
  const shown = all.slice(0, RELATIONSHIP_CAP);
  const isRepoScoped = entity.kind === "services" || entity.kind === "repositories";
  return {
    status: 200,
    capability: CONTEXT_CAPABILITY,
    data: {
      id: entity.id,
      labels: [entity.label],
      name: entity.name,
      file_path: "",
      repo_id: isRepoScoped ? `repository:${entity.name}` : "",
      repo_name: isRepoScoped ? entity.name : "",
      language: "",
      start_line: 0,
      end_line: 0,
      relationships: shown,
      metadata: { source: "demo_fixture", kind: entity.kind },
      result_limits: {
        limit: RELATIONSHIP_CAP,
        ordering: "deterministic",
        relationship_count: all.length,
        truncated: all.length > RELATIONSHIP_CAP,
        drilldown_basis: "target_id",
        drilldown_tool: "get_relationship_evidence",
        context_path: `/api/v0/entities/${entity.id}/context`,
      },
      partial_reasons: [],
    },
  };
}

// nodesWorkbenchResponse answers one /nodes read, or null when the path is
// not a /nodes route.
export function nodesWorkbenchResponse(
  path: string,
  params: URLSearchParams,
): NodesDoubleResult | null {
  if (path === "/api/v0/graph/entities") return inventoryResponse(params);
  const context = CONTEXT_PATH.exec(path);
  if (context !== null) return contextResponse(context[1] ?? "");
  return null;
}
