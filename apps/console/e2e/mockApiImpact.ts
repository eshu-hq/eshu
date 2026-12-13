// mockApiImpact.ts — Wire-faithful Playwright mocks for the /impact workbench.
//
// Shapes mirror the Go handlers (go/internal/query/impact/: blast_radius.go,
// change_surface_investigation.go + change_surface_code.go, trace_deployment.go;
// go/internal/query/evidence/deployable_unit_packet.go) and the console demo
// fixtures (apps/console/src/api/demoImpactFixtures.ts). Request validation
// mirrors the server: an unknown body field (querycontract.ReadJSON uses
// DisallowUnknownFields) or a missing required field answers 400 with the plain
// querycontract.WriteError body ({error, detail}), and an unknown trace service
// answers the typed 404 envelope. The default checkout-service fixtures agree
// on workload and repository identity, so the change-surface and deployment
// graphs are both selectable. mockApiImpact.test.ts drives these bodies
// through the real console loaders.

import type { Route } from "playwright";
import { envelope } from "./mockApi.ts";

export const IMPACT_MOCK_SERVICE = "checkout-service";
export const IMPACT_MOCK_PACKET = { generationId: "gen-demo-1", scopeId: "scope-demo" } as const;

/** Service whose trace disagrees with the change-surface identity. */
export const IMPACT_MOCK_DISAGREEING_SERVICE = "ledger-service";

const BLAST_TARGET_TYPES = new Set([
  "crossplane_xrd",
  "repository",
  "sql_table",
  "terraform_module",
]);
const CHANGE_SURFACE_TARGET_FIELDS = [
  "target",
  "service_name",
  "workload_id",
  "resource_id",
  "module_id",
  "topic",
  "query",
] as const;

// Body fields each POST route's Go request struct decodes; anything else is
// rejected exactly as ReadJSON rejects it.
const REQUEST_FIELDS: Readonly<Record<string, ReadonlySet<string>>> = {
  "/api/v0/impact/blast-radius": new Set(["limit", "target", "target_type"]),
  "/api/v0/impact/change-surface/investigate": new Set([
    "changed_paths",
    "environment",
    "limit",
    "max_depth",
    "module_id",
    "offset",
    "query",
    "repo_id",
    "resource_id",
    "service_name",
    "target",
    "target_type",
    "topic",
    "workload_id",
  ]),
  "/api/v0/impact/trace-deployment-chain": new Set([
    "direct_only",
    "evidence_detail",
    "include_related_module_usage",
    "max_depth",
    "sections",
    "service_name",
  ]),
};

export interface ImpactMockResponse {
  readonly body: unknown;
  readonly status: number;
}

type Body = Readonly<Record<string, unknown>>;

/** Mock response for an /impact workbench request, or null for other routes. */
export function impactMockResponse(
  path: string,
  method: string,
  params: URLSearchParams,
  body: unknown,
): ImpactMockResponse | null {
  const record: Body = typeof body === "object" && body !== null ? (body as Body) : {};
  const allowed = method === "POST" ? REQUEST_FIELDS[path] : undefined;
  const unknownField = Object.keys(record).find((key) => allowed?.has(key) === false);
  if (unknownField !== undefined) {
    return badRequest(`invalid JSON: json: unknown field "${unknownField}"`);
  }
  if (method === "POST" && path === "/api/v0/impact/blast-radius") return blastRadius(record);
  if (method === "POST" && path === "/api/v0/impact/change-surface/investigate") {
    return changeSurface(record);
  }
  if (method === "POST" && path === "/api/v0/impact/trace-deployment-chain") {
    return deploymentTrace(record);
  }
  if (method === "GET" && path === "/api/v0/investigations/deployable-unit/packet") {
    return deployableUnitPacket(params);
  }
  return null;
}

export async function handleImpactRoute(
  route: Route,
  path: string,
  method: string,
  params: URLSearchParams,
): Promise<boolean> {
  const request = route.request();
  const body = method === "POST" ? (request.postDataJSON() as unknown) : null;
  const response = impactMockResponse(path, method, params, body);
  if (response === null) return false;
  await route.fulfill({
    body: JSON.stringify(response.body),
    contentType: "application/json",
    status: response.status,
  });
  return true;
}

function text(record: Body, key: string): string {
  const value = record[key];
  return typeof value === "string" ? value.trim() : "";
}

function badRequest(detail: string): ImpactMockResponse {
  return { body: { detail, error: "Bad Request" }, status: 400 };
}

function ok(data: unknown, capability: string): ImpactMockResponse {
  return { body: envelope(data, capability), status: 200 };
}

function boundedPositiveInt(raw: unknown, fallback: number, max: number): number {
  if (typeof raw !== "number" || !Number.isFinite(raw)) return fallback;
  const value = Math.trunc(raw);
  if (value <= 0) return fallback;
  return Math.min(value, max);
}

// ── POST /api/v0/impact/blast-radius ──

function blastRadius(record: Body): ImpactMockResponse {
  const target = text(record, "target");
  const targetType = text(record, "target_type");
  if (target === "") return badRequest("target is required");
  if (targetType === "") return badRequest("target_type is required");
  if (!BLAST_TARGET_TYPES.has(targetType)) {
    return badRequest(`unsupported target_type: ${targetType}`);
  }
  const affected =
    target === IMPACT_MOCK_SERVICE
      ? [
          {
            claim: "runtime dependency",
            hops: 1,
            repo: "payments-api",
            repo_id: "repository:payments-api",
            risk: "high",
            tier: "tier-1",
          },
          {
            claim: "ledger write path",
            hops: 2,
            repo: "ledger-service",
            repo_id: "repository:ledger-service",
            risk: "medium",
            tier: "tier-1",
          },
        ]
      : [];
  return ok(
    {
      affected,
      affected_count: affected.length,
      limit: boundedPositiveInt(record.limit, 50, 200),
      target,
      target_type: targetType,
      truncated: false,
    },
    "platform_impact.blast_radius",
  );
}

// ── POST /api/v0/impact/change-surface/investigate ──

function changeSurface(record: Body): ImpactMockResponse {
  const changedPaths = Array.isArray(record.changed_paths) ? record.changed_paths : [];
  const target = CHANGE_SURFACE_TARGET_FIELDS.map((key) => text(record, key)).find(
    (value) => value !== "",
  );
  if (target === undefined && changedPaths.length === 0) {
    return badRequest(
      "target, service_name, workload_id, resource_id, module_id, topic, or changed_paths is required",
    );
  }
  if (changedPaths.length > 0 && text(record, "repo_id") === "") {
    return badRequest("repo_id is required when changed_paths are provided");
  }
  const targetType = text(record, "service_name") !== "" ? "service" : text(record, "target_type");
  const limit = boundedPositiveInt(record.limit, 25, 100);
  const maxDepth = boundedPositiveInt(record.max_depth, 4, 8);
  const known = target === IMPACT_MOCK_SERVICE || target === IMPACT_MOCK_DISAGREEING_SERVICE;
  const scope = {
    changed_paths: [],
    environment: text(record, "environment"),
    limit,
    max_depth: maxDepth,
    repo_id: text(record, "repo_id"),
    target: target ?? "",
    target_type: targetType,
  };
  if (!known) {
    return ok(
      {
        ...emptyChangeSurface(limit, maxDepth),
        scope,
        // Same shape as the Go changeSurfaceNoTargetResolution.
        target_resolution: {
          candidates: [],
          input: target ?? "",
          status: "no_match",
          target_type: targetType,
          truncated: false,
        },
      },
      "platform_impact.change_surface",
    );
  }
  const repository = targetType === "repository";
  const name = target ?? IMPACT_MOCK_SERVICE;
  const selected = repository
    ? {
        depth: 0,
        id: `repository:${name}`,
        labels: ["Repository"],
        name,
        repo_id: `repository:${name}`,
      }
    : {
        depth: 0,
        id: `workload:${name}`,
        labels: ["Workload"],
        name,
        repo_id: `repository:${name}`,
      };
  const direct = [
    impactNode(1, "workload:payments-api", ["Workload"], "payments-api", "repository:payments-api"),
    impactNode(
      1,
      "cloud:checkout-assets",
      ["CloudResource"],
      "checkout-assets",
      `repository:${name}`,
    ),
  ];
  const transitive = [
    impactNode(
      2,
      "workload:ledger-service",
      ["Workload"],
      "ledger-service",
      "repository:ledger-service",
    ),
  ];
  const symbols = touchedSymbols(`repository:${name}`);
  return ok(
    {
      code_surface: {
        coverage: {
          changed_path_count: 0,
          limit,
          query_shape: "service_name",
          returned_symbols: symbols.length,
          truncated: false,
        },
        matched_file_count: 4,
        source_backends: ["content_store"],
        symbol_count: symbols.length,
        topic: `${name} routes, deployment, dependencies, consumers, and infrastructure changes`,
        touched_symbols: symbols,
        truncated: false,
      },
      coverage: {
        code_symbol_count: symbols.length,
        direct_count: direct.length,
        limit,
        max_depth: maxDepth,
        query_shape: "resolved_change_surface_traversal",
        transitive_count: transitive.length,
        truncated: false,
      },
      direct_impact: direct,
      impact_summary: {
        direct_count: direct.length,
        total_count: direct.length + transitive.length,
        transitive_count: transitive.length,
      },
      recommended_next_calls: [{ args: { service_name: name }, tool: "trace_deployment_chain" }],
      scope,
      source_backend: "hybrid_graph_and_content",
      target_resolution: {
        input: name,
        selected,
        status: "resolved",
        target_type: targetType,
        truncated: false,
      },
      transitive_impact: transitive,
      truncated: false,
    },
    "platform_impact.change_surface",
  );
}

function impactNode(
  depth: number,
  id: string,
  labels: readonly string[],
  name: string,
  repoId: string,
): Record<string, unknown> {
  return { depth, environment: "prod-us-east-1", id, labels, name, repo_id: repoId };
}

function touchedSymbols(repoId: string): readonly Record<string, unknown>[] {
  const files = [
    ["createCheckout", "src/checkout/create.ts"],
    ["capturePayment", "src/checkout/payment.ts"],
    ["reserveInventory", "src/checkout/inventory.ts"],
    ["publishOrderEvent", "src/events/order.ts"],
    ["checkoutRouter", "src/routes/checkout.ts"],
    ["CheckoutConfig", "src/config.ts"],
    ["ledgerClient", "src/clients/ledger.ts"],
  ] as const;
  return files.map(([name, path], index) => ({
    end_line: 40 + index,
    entity_id: `entity:${name}`,
    entity_name: name,
    entity_type: "Function",
    language: "typescript",
    relative_path: path,
    repo_id: repoId,
    source_handle: { end_line: 40 + index, relative_path: path, repo_id: repoId, start_line: 10 },
    start_line: 10,
  }));
}

function emptyChangeSurface(limit: number, maxDepth: number): Record<string, unknown> {
  return {
    code_surface: {
      matched_file_count: 0,
      source_backends: [],
      symbol_count: 0,
      touched_symbols: [],
    },
    coverage: {
      direct_count: 0,
      limit,
      max_depth: maxDepth,
      query_shape: "resolved_change_surface_traversal",
      transitive_count: 0,
      truncated: false,
    },
    direct_impact: [],
    impact_summary: { direct_count: 0, total_count: 0, transitive_count: 0 },
    source_backend: "hybrid_graph_and_content",
    transitive_impact: [],
    truncated: false,
  };
}

// ── POST /api/v0/impact/trace-deployment-chain ──

function deploymentTrace(record: Body): ImpactMockResponse {
  const serviceName = text(record, "service_name");
  if (serviceName === "") return badRequest("service_name is required");
  if (serviceName !== IMPACT_MOCK_SERVICE && serviceName !== IMPACT_MOCK_DISAGREEING_SERVICE) {
    return {
      body: {
        data: null,
        error: { code: "service_not_found", message: "service not found" },
        truth: null,
      },
      status: 404,
    };
  }
  const workloadId =
    serviceName === IMPACT_MOCK_DISAGREEING_SERVICE
      ? "workload:ledger-service-legacy"
      : `workload:${serviceName}`;
  const repoId = `repository:${serviceName}`;
  const instanceId = `instance:${serviceName}:prod`;
  const platformId = `platform:ecs:${serviceName}-prod`;
  return ok(
    {
      cloud_resources: [
        { id: "cloud:checkout-assets", name: "checkout-assets", resource_type: "aws_s3_bucket" },
        { id: "cloud:checkout-queue", name: "checkout-events", resource_type: "aws_sqs_queue" },
      ],
      deployment_facts: [
        {
          confidence: 0.98,
          reason: "canonical deployment source",
          target: "checkout-deploy",
          target_id: "repository:checkout-deploy",
          type: "DEPLOYS_FROM",
        },
      ],
      deployment_overview: { environments: ["prod-us-east-1"], strategy: "rolling" },
      deployment_sources: [
        {
          confidence: 0.98,
          path: "apps/checkout-service.yaml",
          reason: "canonical deployment source",
          relationship_type: "DEPLOYS_FROM",
          repo_id: "repository:checkout-deploy",
          repo_name: "checkout-deploy",
          source_id: "repository:checkout-deploy",
          target_id: repoId,
        },
      ],
      image_refs: [`registry.example/demo/${serviceName}@sha256:${"0".repeat(64)}`],
      instances: [
        {
          environment: "prod-us-east-1",
          instance_id: instanceId,
          platforms: [
            {
              platform_id: platformId,
              platform_kind: "ecs",
              platform_name: `${serviceName}-prod`,
              topology_basis: "direct_runtime",
              topology_edges: [
                { relationship_type: "RUNS_ON", source_id: instanceId, target_id: platformId },
              ],
            },
          ],
        },
      ],
      k8s_resources: [],
      repo_id: repoId,
      repo_name: serviceName,
      service_name: serviceName,
      story: `${serviceName} deploys from checkout-deploy to ECS in prod-us-east-1 (account 123456789012).`,
      topology_edges: [
        { relationship_type: "DEFINES", source_id: repoId, target_id: workloadId },
        { relationship_type: "INSTANCE_OF", source_id: instanceId, target_id: workloadId },
      ],
      workload_id: workloadId,
    },
    "platform_impact.deployment_chain",
  );
}

// ── GET /api/v0/investigations/deployable-unit/packet ──

function deployableUnitPacket(params: URLSearchParams): ImpactMockResponse {
  const scopeId = params.get("scope_id")?.trim() ?? "";
  const generationId = params.get("generation_id")?.trim() ?? "";
  if (scopeId === "" || generationId === "") {
    return badRequest("scope_id and generation_id are required");
  }
  const repositoryId = params.get("repository_id")?.trim() ?? "";
  const maxSourceFacts = Number(params.get("max_source_facts") ?? "200");
  return ok(
    {
      answer: {
        summary: `Deployable unit ${scopeId} is admitted for generation ${generationId}.`,
        supported: true,
        truth_class: "exact",
      },
      bounds: { max_source_facts: maxSourceFacts, truncated: false },
      graph_answers: [{ id: "graph:deploy:1", present: true, relation: "DEPLOYS_FROM" }],
      identity: {
        family: "deployable_unit",
        scope: {
          generation_id: generationId,
          scope_id: scopeId,
          ...(repositoryId === "" ? {} : { repository_id: repositoryId }),
        },
      },
      missing_evidence: [{ hop: "runtime_workload", reason: "workload edge missing" }],
      packet_id: `investigation-evidence-packet:${scopeId}:${generationId}`,
      reducer_decisions: [{ id: "decision:deploy:1", state: "admitted" }],
      redaction: { profile: "share_safe_v2" },
      reproduce: [{ kind: "http", route: "/api/v0/investigations/deployable-unit/packet" }],
      schema: "investigation_evidence_packet.v2",
      source_facts: [{ evidence_family: "admission_decision", fact_id: "fact:deploy:1" }],
      validation: { valid: true },
    },
    "admission_decisions.list",
  );
}
