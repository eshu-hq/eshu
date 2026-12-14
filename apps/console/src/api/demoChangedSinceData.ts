// api/demoChangedSinceData.ts
// Synthetic seed data for the /changed-since demo and Playwright mock builders (#12821).

import type { ChangeClassification } from "./changedSince";

export interface DemoGenerationRow {
  readonly collector_kind: string;
  readonly current_active_generation_id: string;
  readonly generation_id: string;
  readonly is_active: boolean;
  readonly observed_at: string;
  readonly queue_status: {
    readonly dead_letter: number;
    readonly failed: number;
    readonly in_flight: number;
    readonly outstanding: number;
    readonly retrying: number;
    readonly succeeded: number;
    readonly total: number;
  };
  readonly repository: string;
  readonly scope_id: string;
  readonly scope_kind: string;
  readonly source_system: string;
  readonly status: string;
  readonly trigger_kind: string;
}

export interface DemoSample {
  readonly fact_kind: string;
  readonly stable_fact_key: string;
}

export interface DemoCategorySeed {
  readonly category: string;
  readonly counts: Record<ChangeClassification, number>;
  readonly samples: Record<ChangeClassification, readonly DemoSample[]>;
}

export const KNOWN_DEMO_SERVICE_IDS: ReadonlySet<string> = new Set([
  "checkout-service",
  "service:checkout-service",
  "component:default/checkout-service",
  "payments-api",
  "service:payments-api",
  "component:default/payments-api",
  "service:checkout-worker",
  "component:default/checkout-worker",
  "ledger-service",
  "search-api",
  "listing-indexer",
  "notifications",
  "auth-gateway",
  "reporting-jobs",
  "service:ambiguous-checkout",
]);

export const AMBIGUOUS_DEMO_SERVICE_SCOPES: Readonly<Record<string, readonly string[]>> = {
  "service:ambiguous-checkout": [
    "git-repository-scope:sample/checkout-service",
    "git-repository-scope:sample/checkout-legacy",
  ],
};

export const DEMO_GENERATIONS: readonly DemoGenerationRow[] = buildDemoGenerations();

function buildDemoGenerations(): readonly DemoGenerationRow[] {
  const checkoutRows: DemoGenerationRow[] = Array.from({ length: 12 }, (_, index) => {
    const seq = 12 - index;
    const isActive = seq === 12;
    const status = isActive ? "active" : seq === 10 ? "completed" : "superseded";
    const day = String(seq + 1).padStart(2, "0");
    return {
      collector_kind: "git",
      current_active_generation_id: "gen-checkout-012",
      generation_id: `gen-checkout-${String(seq).padStart(3, "0")}`,
      is_active: isActive,
      observed_at: `2026-06-${day}T18:00:00Z`,
      queue_status: {
        dead_letter: 0,
        failed: 0,
        in_flight: 0,
        outstanding: 0,
        retrying: 0,
        succeeded: 14,
        total: 14,
      },
      repository: "repository:checkout-service",
      scope_id: "git-repository-scope:sample/checkout-service",
      scope_kind: "repository",
      source_system: "github",
      status,
      trigger_kind: "scheduled",
    };
  });

  const paymentsRows: DemoGenerationRow[] = Array.from({ length: 4 }, (_, index) => {
    const seq = 4 - index;
    const isActive = seq === 4;
    const day = String(seq + 10).padStart(2, "0");
    return {
      collector_kind: "git",
      current_active_generation_id: "gen-payments-004",
      generation_id: `gen-payments-${String(seq).padStart(3, "0")}`,
      is_active: isActive,
      observed_at: `2026-06-${day}T16:30:00Z`,
      queue_status: {
        dead_letter: 0,
        failed: 0,
        in_flight: 0,
        outstanding: 0,
        retrying: 0,
        succeeded: 8,
        total: 8,
      },
      repository: "repository:payments-api",
      scope_id: "git-repository-scope:sample/payments-api",
      scope_kind: "repository",
      source_system: "github",
      status: isActive ? "active" : "superseded",
      trigger_kind: "scheduled",
    };
  });

  const secondaryRepos = ["ledger-service", "frontend-app", "lib-common", "infra-config"] as const;
  const secondaryRows: DemoGenerationRow[] = secondaryRepos.flatMap((repo, repoIdx) =>
    [2, 1].map((seq) => ({
      collector_kind: "git",
      current_active_generation_id: `gen-${repo}-002`,
      generation_id: `gen-${repo}-00${seq}`,
      is_active: seq === 2,
      observed_at: `2026-06-${String(10 + seq - repoIdx).padStart(2, "0")}T15:00:00Z`,
      queue_status: {
        dead_letter: 0,
        failed: 0,
        in_flight: 0,
        outstanding: 0,
        retrying: 0,
        succeeded: 6,
        total: 6,
      },
      repository: `repository:${repo}`,
      scope_id: `git-repository-scope:sample/${repo}`,
      scope_kind: "repository",
      source_system: "github",
      status: seq === 2 ? "active" : "superseded",
      trigger_kind: "scheduled",
    })),
  );

  return [...checkoutRows, ...paymentsRows, ...secondaryRows];
}

export function repoCategorySeeds(repositoryId: string): readonly DemoCategorySeed[] {
  const addedFiles: DemoSample[] = Array.from({ length: 30 }, (_, index) => ({
    fact_kind: "file",
    stable_fact_key: `file:${repositoryId}:src/handlers/delta_${String(index + 1).padStart(2, "0")}.ts`,
  }));
  return [
    {
      category: "files",
      counts: { added: 30, retired: 2, superseded: 1, unchanged: 3, updated: 4 },
      samples: {
        added: addedFiles,
        retired: [
          { fact_kind: "file", stable_fact_key: `file:${repositoryId}:legacy/retry_policy.yaml` },
          { fact_kind: "file", stable_fact_key: `file:${repositoryId}:legacy/v1_routes.ts` },
        ],
        superseded: [{ fact_kind: "service_owner", stable_fact_key: "owner:team-legacy-checkout" }],
        unchanged: [
          { fact_kind: "file", stable_fact_key: `file:${repositoryId}:src/server.ts` },
          { fact_kind: "file", stable_fact_key: `file:${repositoryId}:src/config.ts` },
          { fact_kind: "file", stable_fact_key: `file:${repositoryId}:src/health.ts` },
        ],
        updated: [
          { fact_kind: "file", stable_fact_key: `file:${repositoryId}:src/checkout/cart.ts` },
          { fact_kind: "file", stable_fact_key: `file:${repositoryId}:src/checkout/pricing.ts` },
          { fact_kind: "file", stable_fact_key: `file:${repositoryId}:src/checkout/tax.ts` },
          { fact_kind: "file", stable_fact_key: `file:${repositoryId}:src/checkout/totals.ts` },
        ],
      },
    },
    {
      category: "content_entities",
      counts: { added: 2, retired: 0, superseded: 0, unchanged: 2, updated: 1 },
      samples: {
        added: [
          {
            fact_kind: "content_entity",
            stable_fact_key: `fn:${repositoryId}:src/handlers/delta_01.ts#handleDelta`,
          },
          {
            fact_kind: "content_entity",
            stable_fact_key: `fn:${repositoryId}:src/handlers/delta_02.ts#verifyWindow`,
          },
        ],
        retired: [],
        superseded: [],
        unchanged: [
          {
            fact_kind: "content_entity",
            stable_fact_key: `fn:${repositoryId}:src/server.ts#startServer`,
          },
          {
            fact_kind: "content_entity",
            stable_fact_key: `fn:${repositoryId}:src/health.ts#healthz`,
          },
        ],
        updated: [
          {
            fact_kind: "content_entity",
            stable_fact_key: `fn:${repositoryId}:src/checkout/pricing.ts#computeTotal`,
          },
        ],
      },
    },
    {
      category: "facts",
      counts: { added: 3, retired: 1, superseded: 1, unchanged: 2, updated: 2 },
      samples: {
        added: [
          { fact_kind: "terraform_resource", stable_fact_key: "aws_sqs_queue.checkout_events" },
          { fact_kind: "route_surface", stable_fact_key: "POST /v2/checkout/session" },
          { fact_kind: "package_dependency", stable_fact_key: "pkg:npm/checkout-sdk@2.4.0" },
        ],
        retired: [{ fact_kind: "route_surface", stable_fact_key: "POST /v1/checkout/legacy" }],
        superseded: [
          { fact_kind: "deployment_lane", stable_fact_key: "ecs:demo-prod:checkout-v1" },
        ],
        unchanged: [
          { fact_kind: "terraform_resource", stable_fact_key: "aws_iam_role.checkout_task" },
          { fact_kind: "terraform_resource", stable_fact_key: "aws_cloudwatch_log_group.checkout" },
        ],
        updated: [
          { fact_kind: "terraform_resource", stable_fact_key: "aws_ecs_service.checkout_service" },
          { fact_kind: "container_image", stable_fact_key: "oci:sample/checkout-service:v2.4.0" },
        ],
      },
    },
  ];
}

export function serviceCategorySeeds(serviceId: string): readonly DemoCategorySeed[] {
  const addedRuntime: DemoSample[] = Array.from({ length: 30 }, (_, index) => ({
    fact_kind: "service_runtime_endpoint",
    stable_fact_key: `${serviceId}:endpoint:route_${String(index + 1).padStart(2, "0")}`,
  }));
  return [
    {
      category: "ownership",
      counts: { added: 1, retired: 0, superseded: 1, unchanged: 1, updated: 1 },
      samples: {
        added: [
          { fact_kind: "service_owner", stable_fact_key: `owner:${serviceId}:team-commerce` },
        ],
        retired: [],
        superseded: [
          { fact_kind: "service_owner", stable_fact_key: `owner:${serviceId}:team-core-v1` },
        ],
        unchanged: [{ fact_kind: "service_tier", stable_fact_key: `tier:${serviceId}:tier-1` }],
        updated: [
          { fact_kind: "oncall_schedule", stable_fact_key: `oncall:${serviceId}:primary-commerce` },
        ],
      },
    },
    {
      category: "deployment",
      counts: { added: 30, retired: 1, superseded: 0, unchanged: 1, updated: 2 },
      samples: {
        added: addedRuntime,
        retired: [
          { fact_kind: "workload_replica", stable_fact_key: `${serviceId}:legacy-canary-lane` },
        ],
        superseded: [],
        unchanged: [{ fact_kind: "ecs_cluster", stable_fact_key: `ecs:demo-prod:${serviceId}` }],
        updated: [
          { fact_kind: "container_image", stable_fact_key: `image:sample/${serviceId}:2026.06.13` },
          { fact_kind: "helm_release", stable_fact_key: `helm:demo-prod:${serviceId}` },
        ],
      },
    },
    {
      category: "runtime",
      counts: { added: 1, retired: 0, superseded: 0, unchanged: 1, updated: 1 },
      samples: {
        added: [{ fact_kind: "runtime_region", stable_fact_key: `runtime:${serviceId}:us-east-1` }],
        retired: [],
        superseded: [],
        unchanged: [
          { fact_kind: "runtime_version", stable_fact_key: `runtime:${serviceId}:node-22` },
        ],
        updated: [
          { fact_kind: "telemetry_exporter", stable_fact_key: `runtime:${serviceId}:otel-v2` },
        ],
      },
    },
    {
      category: "dependencies",
      counts: { added: 2, retired: 1, superseded: 0, unchanged: 1, updated: 0 },
      samples: {
        added: [
          { fact_kind: "service_dependency", stable_fact_key: `${serviceId}->payments-api` },
          { fact_kind: "service_dependency", stable_fact_key: `${serviceId}->ledger-worker` },
        ],
        retired: [
          { fact_kind: "service_dependency", stable_fact_key: `${serviceId}->legacy-quote-svc` },
        ],
        superseded: [],
        unchanged: [
          { fact_kind: "service_dependency", stable_fact_key: `${serviceId}->auth-gateway` },
        ],
        updated: [],
      },
    },
    {
      category: "docs",
      counts: { added: 1, retired: 0, superseded: 0, unchanged: 1, updated: 0 },
      samples: {
        added: [{ fact_kind: "service_doc", stable_fact_key: `doc:${serviceId}:runbook/failover` }],
        retired: [],
        superseded: [],
        unchanged: [{ fact_kind: "service_doc", stable_fact_key: `doc:${serviceId}:README.md` }],
        updated: [],
      },
    },
    {
      category: "incidents",
      counts: { added: 0, retired: 0, superseded: 0, unchanged: 1, updated: 0 },
      samples: {
        added: [],
        retired: [],
        superseded: [],
        unchanged: [
          { fact_kind: "incident_review", stable_fact_key: `incident:${serviceId}:postmortem-01` },
        ],
        updated: [],
      },
    },
    {
      category: "vulnerabilities",
      counts: { added: 1, retired: 0, superseded: 0, unchanged: 1, updated: 0 },
      samples: {
        added: [
          {
            fact_kind: "vulnerability_finding",
            stable_fact_key: `vuln:${serviceId}:CVE-2025-55182`,
          },
        ],
        retired: [],
        superseded: [],
        unchanged: [
          {
            fact_kind: "vulnerability_finding",
            stable_fact_key: `vuln:${serviceId}:CVE-2024-0001`,
          },
        ],
        updated: [],
      },
    },
  ];
}
