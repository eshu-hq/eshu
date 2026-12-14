// api/demoRelationshipsWorkbenchData.ts
// Synthetic demo/E2E catalog counts and concrete edges shared by the demo
// router and Playwright E2E mock (#12817). All identifiers are synthetic.

import {
  CANONICAL_RELATIONSHIP_VERBS,
  CANONICAL_SOURCE_TOOL_SET,
  CANONICAL_VERB_BY_UPPER,
  type CanonicalRelationshipVerb,
} from "./relationshipVocabulary";

export { CANONICAL_SOURCE_TOOL_SET, CANONICAL_VERB_BY_UPPER };

export interface DemoRelationshipVerbMeta extends CanonicalRelationshipVerb {
  readonly defaultCount: number;
  readonly defaultSourceTools?: Readonly<Record<string, number>>;
}

export interface DemoRelationshipEdgeRow {
  readonly sourceLabel: string;
  readonly sourceKey: string;
  readonly targetKey: string;
  readonly source_id: string;
  readonly source_name: string;
  readonly target_id: string;
  readonly target_name: string;
  readonly evidence?: string;
  readonly source_tool?: string;
}

const DEMO_VERB_COUNTS: Readonly<Record<string, number>> = {
  CALLS: 1420,
  IMPORTS: 1840,
  INHERITS: 94,
  REFERENCES: 620,
  OVERRIDES: 48,
  QUERIES_TABLE: 36,
  DEPLOYS_FROM: 42,
  INSTANCE_OF: 38,
  RECONCILES_FROM: 16,
  PROVISIONS_DEPENDENCY_FOR: 84,
  USES_MODULE: 112,
  DISCOVERS_CONFIG_IN: 54,
  MANAGES: 22,
  ATLANTIS_DEPENDS_ON: 12,
  USES_WORKFLOW: 14,
  SATISFIED_BY: 18,
  READS_REMOTE_STATE: 15,
  RUNS_ON: 46,
  AWS_lambda_function_uses_image: 8,
  DEPENDS_ON: 280,
  INVOKES_CLOUD_ACTION: 64,
  READS_CONFIG_FROM: 34,
  TAINT_FLOWS_TO: 19,
};

const DEMO_VERB_SOURCE_TOOLS: Readonly<Record<string, Readonly<Record<string, number>>>> = {
  DEPLOYS_FROM: { argocd: 14, helm: 28 },
  PROVISIONS_DEPENDENCY_FOR: { crossplane: 20, terraform: 64 },
  USES_MODULE: { terraform: 96, terragrunt: 16 },
  DISCOVERS_CONFIG_IN: { argocd: 30, kustomize: 24 },
  RUNS_ON: { aws: 14, kubernetes: 32 },
  DEPENDS_ON: { helm: 65, terraform: 215 },
  READS_CONFIG_FROM: { helm: 20, kustomize: 14 },
};

export const DEMO_RELATIONSHIP_VERBS: readonly DemoRelationshipVerbMeta[] =
  CANONICAL_RELATIONSHIP_VERBS.map((entry) => {
    const tools = DEMO_VERB_SOURCE_TOOLS[entry.verb];
    return {
      ...entry,
      defaultCount: DEMO_VERB_COUNTS[entry.verb] ?? 10,
      ...(tools ? { defaultSourceTools: tools } : {}),
    };
  });

function pad2(n: number): string {
  return String(n).padStart(2, "0");
}

function buildImportEdges(): readonly DemoRelationshipEdgeRow[] {
  const core: DemoRelationshipEdgeRow[] = [
    {
      sourceLabel: "File",
      sourceKey: "server/index.ts",
      targetKey: "express@ts",
      source_id: "file:checkout-service/server/index.ts",
      source_name: "server/index.ts",
      target_id: "express@ts",
      target_name: "express",
      evidence: "import statement",
    },
    {
      sourceLabel: "File",
      sourceKey: "src/auth.ts",
      targetKey: "jsonwebtoken@ts",
      source_id: "file:checkout-service/src/auth.ts",
      source_name: "src/auth.ts",
      target_id: "jsonwebtoken@ts",
      target_name: "jsonwebtoken",
      evidence: "import statement",
    },
  ];
  const modules = [
    "telemetry-sdk",
    "schema-validator",
    "http-client",
    "retry-policy",
    "ledger-types",
    "metrics-core",
  ];
  for (let i = 1; i <= 60; i += 1) {
    const filePath = `src/handlers/checkout_${pad2(i)}.ts`;
    const mod = modules[(i - 1) % modules.length] ?? "http-client";
    core.push({
      sourceLabel: "File",
      sourceKey: filePath,
      targetKey: `${mod}@ts`,
      source_id: `file:checkout-service/${filePath}`,
      source_name: filePath,
      target_id: `${mod}@ts`,
      target_name: mod,
      evidence: "static module import",
    });
  }
  return sortEdges(core);
}

function buildCallsEdges(): readonly DemoRelationshipEdgeRow[] {
  const rows: DemoRelationshipEdgeRow[] = [];
  for (let i = 1; i <= 58; i += 1) {
    const src = `fn:checkout-service:handleOrder${pad2(i)}`;
    const tgt = `fn:payments-api:authorizeCharge${pad2(((i - 1) % 12) + 1)}`;
    rows.push({
      sourceLabel: "Function",
      sourceKey: src,
      targetKey: tgt,
      source_id: src,
      source_name: `handleOrder${pad2(i)}`,
      target_id: tgt,
      target_name: `authorizeCharge${pad2(((i - 1) % 12) + 1)}`,
      evidence: "direct call expression",
    });
  }
  return sortEdges(rows);
}

function buildDependsOnEdges(): readonly DemoRelationshipEdgeRow[] {
  const rows: DemoRelationshipEdgeRow[] = [];
  const targets = [
    "payments-api",
    "ledger-service",
    "lib-common",
    "infra-config",
    "orders-worker",
    "audit-sink",
  ];
  for (let i = 1; i <= 36; i += 1) {
    const srcName = `service-stack-${pad2(i)}`;
    const tgtName = targets[(i - 1) % targets.length] ?? "payments-api";
    const tool = i % 3 === 0 ? "helm" : "terraform";
    rows.push({
      sourceLabel: "Repository",
      sourceKey: `repository:${srcName}`,
      targetKey: `repository:${tgtName}`,
      source_id: `repository:${srcName}`,
      source_name: srcName,
      target_id: `repository:${tgtName}`,
      target_name: tgtName,
      evidence: tool === "terraform" ? "terraform module dependency" : "helm chart dependency",
      source_tool: tool,
    });
  }
  for (let i = 1; i <= 20; i += 1) {
    const srcName = `workload-checkout-${pad2(i)}`;
    const tgtName = targets[(i + 1) % targets.length] ?? "ledger-service";
    rows.push({
      sourceLabel: "Workload",
      sourceKey: `workload:${srcName}`,
      targetKey: `workload:${tgtName}`,
      source_id: `workload:${srcName}`,
      source_name: srcName,
      target_id: `workload:${tgtName}`,
      target_name: tgtName,
      evidence: "runtime service dependency",
    });
  }
  return sortEdges(rows);
}

function buildDeploysFromEdges(): readonly DemoRelationshipEdgeRow[] {
  const rows: DemoRelationshipEdgeRow[] = [];
  const services = [
    "checkout-service",
    "payments-api",
    "ledger-service",
    "frontend-app",
    "orders-worker",
    "notifications-api",
  ];
  for (let i = 1; i <= 30; i += 1) {
    const svc = services[(i - 1) % services.length] ?? "checkout-service";
    const env = i % 2 === 0 ? "staging" : "prod";
    const tool = i % 3 === 0 ? "argocd" : "helm";
    const srcId = `repository:deploy-${env}-${pad2(i)}`;
    const tgtId = `repository:${svc}`;
    rows.push({
      sourceLabel: "Repository",
      sourceKey: srcId,
      targetKey: tgtId,
      source_id: srcId,
      source_name: `deploy-${env}-${pad2(i)}`,
      target_id: tgtId,
      target_name: svc,
      evidence: tool === "argocd" ? "ArgoCD Application source" : "Helm release values",
      source_tool: tool,
    });
  }
  return sortEdges(rows);
}

function buildTier2InfraEdges(
  verb: string,
  tools: readonly string[],
  count: number,
  evidence: string,
): readonly DemoRelationshipEdgeRow[] {
  const rows: DemoRelationshipEdgeRow[] = [];
  for (let i = 1; i <= count; i += 1) {
    const tool = tools[(i - 1) % tools.length] ?? "terraform";
    const prefix = verb.toLowerCase().slice(0, 6);
    const srcId = `repository:stack-${prefix}-${pad2(i)}`;
    const tgtId = `repository:module-platform-${pad2(((i - 1) % 8) + 1)}`;
    rows.push({
      sourceLabel: "Repository",
      sourceKey: srcId,
      targetKey: tgtId,
      source_id: srcId,
      source_name: `stack-${prefix}-${pad2(i)}`,
      target_id: tgtId,
      target_name: `module-platform-${pad2(((i - 1) % 8) + 1)}`,
      evidence,
      source_tool: tool,
    });
  }
  return sortEdges(rows);
}

function buildGenericEdges(
  meta: DemoRelationshipVerbMeta,
  count: number,
): readonly DemoRelationshipEdgeRow[] {
  const label = meta.sourceLabels[0] ?? "Entity";
  const rows: DemoRelationshipEdgeRow[] = [];
  const toolKeys = meta.defaultSourceTools ? Object.keys(meta.defaultSourceTools) : [];
  for (let i = 1; i <= count; i += 1) {
    const srcKey = `${label.toLowerCase()}:${meta.verb.toLowerCase()}-src-${pad2(i)}`;
    const tgtKey = `target:${meta.verb.toLowerCase()}-dst-${pad2(i)}`;
    const sourceTool =
      meta.carriesSourceTool && toolKeys.length > 0
        ? toolKeys[(i - 1) % toolKeys.length]
        : undefined;
    rows.push({
      sourceLabel: label,
      sourceKey: srcKey,
      targetKey: tgtKey,
      source_id: srcKey,
      source_name: `${meta.verb.toLowerCase()}-src-${pad2(i)}`,
      target_id: tgtKey,
      target_name: `${meta.verb.toLowerCase()}-dst-${pad2(i)}`,
      evidence: meta.evidence,
      ...(sourceTool ? { source_tool: sourceTool } : {}),
    });
  }
  return sortEdges(rows);
}

function sortEdges(rows: DemoRelationshipEdgeRow[]): readonly DemoRelationshipEdgeRow[] {
  return [...rows].sort(
    (a, b) =>
      cmp(a.sourceLabel, b.sourceLabel) ||
      cmp(a.sourceKey, b.sourceKey) ||
      cmp(a.targetKey, b.targetKey),
  );
}

function cmp(a: string, b: string): number {
  return a < b ? -1 : a > b ? 1 : 0;
}

const EDGES_BY_VERB_CACHE = new Map<string, readonly DemoRelationshipEdgeRow[]>();

export function demoEdgesForVerb(verb: string): readonly DemoRelationshipEdgeRow[] {
  const cached = EDGES_BY_VERB_CACHE.get(verb);
  if (cached) return cached;
  let built: readonly DemoRelationshipEdgeRow[];
  if (verb === "IMPORTS") {
    built = buildImportEdges();
  } else if (verb === "CALLS") {
    built = buildCallsEdges();
  } else if (verb === "DEPENDS_ON") {
    built = buildDependsOnEdges();
  } else if (verb === "DEPLOYS_FROM") {
    built = buildDeploysFromEdges();
  } else if (verb === "USES_MODULE") {
    built = buildTier2InfraEdges(verb, ["terraform", "terragrunt"], 28, "Terraform module block");
  } else if (verb === "PROVISIONS_DEPENDENCY_FOR") {
    built = buildTier2InfraEdges(verb, ["terraform", "crossplane"], 24, "Provisioned resource");
  } else if (verb === "DISCOVERS_CONFIG_IN") {
    built = buildTier2InfraEdges(verb, ["argocd", "kustomize"], 18, "GitOps config discovery");
  } else {
    const meta = DEMO_RELATIONSHIP_VERBS.find((v) => v.verb.toUpperCase() === verb.toUpperCase());
    built = meta ? buildGenericEdges(meta, 12) : [];
  }
  EDGES_BY_VERB_CACHE.set(verb, built);
  return built;
}
