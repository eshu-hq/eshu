// api/demoCatalogWorkbenchData.ts
// Synthetic service-catalog correlation and CODEOWNERS fixtures for demo mode (#12801).
// All repository IDs, entity refs, and team handles are fictional.

export interface DemoCatalogCorrelationWire {
  readonly candidate_repository_ids?: readonly string[];
  readonly correlation_id: string;
  readonly display_name: string;
  readonly drift_kind?: string;
  readonly drift_status?: string;
  readonly entity_ref: string;
  readonly entity_type: string;
  readonly evidence_fact_ids: readonly string[];
  readonly lifecycle: string;
  readonly outcome: string;
  readonly owner_ref: string;
  readonly provenance_only: boolean;
  readonly provider: string;
  readonly reason: string;
  readonly repository_id: string;
  readonly required_anchor_keys?: readonly string[];
  readonly scope_id: string;
  readonly service_id: string;
  readonly tier: string;
  readonly workload_id: string;
}

export interface DemoCodeownersRuleWire {
  readonly order_index: number;
  readonly owner_ref: string;
  readonly pattern: string;
  readonly source_path: string;
}

export interface DemoCodeownersRepoWire {
  readonly default_owners: readonly string[];
  readonly effective_owner: { readonly owner_ref?: string; readonly source?: string };
  readonly has_codeowners: boolean;
  readonly path_override_owners: readonly {
    readonly order_index: number;
    readonly owners: readonly string[];
    readonly pattern: string;
    readonly source_path: string;
  }[];
  readonly repository_id: string;
  readonly repository_name: string;
  readonly rules: readonly DemoCodeownersRuleWire[];
}

export const DEMO_CATALOG_CORRELATIONS: readonly DemoCatalogCorrelationWire[] = [
  {
    correlation_id: "corr:0001:checkout-service",
    display_name: "Checkout Service",
    drift_status: "matches",
    entity_ref: "component:default/checkout-service",
    entity_type: "service",
    evidence_fact_ids: ["fact:catalog:backstage:checkout-1", "fact:repo:checkout-1"],
    lifecycle: "production",
    outcome: "exact",
    owner_ref: "group:default/payments-core",
    provenance_only: false,
    provider: "backstage",
    reason: "matched canonical repository slug and kubernetes workload label",
    repository_id: "repository:checkout-service",
    required_anchor_keys: ["repository_slug", "service_name"],
    scope_id: "git:repository:checkout-service",
    service_id: "service:checkout-service",
    tier: "tier-1",
    workload_id: "workload:checkout-service",
  },
  {
    correlation_id: "corr:0002:checkout-worker",
    display_name: "Checkout Async Worker",
    drift_kind: "owner_mismatch",
    drift_status: "stale",
    entity_ref: "component:default/checkout-worker",
    entity_type: "worker",
    evidence_fact_ids: ["fact:catalog:backstage:checkout-worker-2"],
    lifecycle: "production",
    outcome: "derived",
    owner_ref: "group:default/payments-core",
    provenance_only: false,
    provider: "backstage",
    reason:
      "derived from shared repository manifest; CODEOWNERS declares @example-org/checkout-ops",
    repository_id: "repository:checkout-service",
    scope_id: "git:repository:checkout-service",
    service_id: "service:checkout-worker",
    tier: "tier-2",
    workload_id: "workload:checkout-worker",
  },
  {
    correlation_id: "corr:0003:payments-api",
    display_name: "Payments API",
    drift_status: "matches",
    entity_ref: "component:default/payments-api",
    entity_type: "service",
    evidence_fact_ids: ["fact:catalog:opslevel:payments-1"],
    lifecycle: "production",
    outcome: "exact",
    owner_ref: "group:default/payments-core",
    provenance_only: false,
    provider: "opslevel",
    reason: "verified against repo catalog descriptor and EKS deployment",
    repository_id: "repository:payments-api",
    scope_id: "git:repository:payments-api",
    service_id: "service:payments-api",
    tier: "tier-1",
    workload_id: "workload:payments-api",
  },
  {
    candidate_repository_ids: ["repository:ledger-service", "repository:payments-api"],
    correlation_id: "corr:0004:ledger-settlement",
    display_name: "Ledger Settlement",
    drift_kind: "ambiguous_repository",
    drift_status: "ambiguous",
    entity_ref: "component:default/ledger-settlement",
    entity_type: "service",
    evidence_fact_ids: ["fact:catalog:backstage:ledger-4"],
    lifecycle: "production",
    outcome: "ambiguous",
    owner_ref: "group:default/finance-platform",
    provenance_only: true,
    provider: "backstage",
    reason:
      "two candidate repositories match the catalog annotation; provenance only until disambiguated",
    repository_id: "repository:ledger-service",
    required_anchor_keys: ["repository_url"],
    scope_id: "git:repository:ledger-service",
    service_id: "service:ledger-service",
    tier: "tier-2",
    workload_id: "workload:ledger-service",
  },
  {
    correlation_id: "corr:0005:checkout-billing-cron",
    display_name: "Checkout Billing Cron",
    drift_kind: "missing_workload",
    drift_status: "missing",
    entity_ref: "component:default/checkout-billing-cron",
    entity_type: "worker",
    evidence_fact_ids: ["fact:catalog:backstage:checkout-cron-5"],
    lifecycle: "production",
    outcome: "unresolved",
    owner_ref: "group:default/payments-core",
    provenance_only: true,
    provider: "backstage",
    reason: "declared in catalog-info.yaml but no matching runtime workload observed",
    repository_id: "repository:checkout-service",
    required_anchor_keys: ["service_name"],
    scope_id: "git:repository:checkout-service",
    service_id: "service:checkout-billing-cron",
    tier: "tier-3",
    workload_id: "",
  },
];

export const DEMO_CODEOWNERS_REPOS: readonly DemoCodeownersRepoWire[] = [
  {
    default_owners: ["@example-org/payments-core"],
    effective_owner: { owner_ref: "group:default/payments-core", source: "service_catalog" },
    has_codeowners: true,
    path_override_owners: [
      {
        order_index: 1,
        owners: ["@example-org/security-platform"],
        pattern: "/infra/terraform/**",
        source_path: ".github/CODEOWNERS",
      },
      {
        order_index: 2,
        owners: ["@example-org/checkout-ops", "@example-org/payments-core"],
        pattern: "/src/payments/**",
        source_path: ".github/CODEOWNERS",
      },
    ],
    repository_id: "repository:checkout-service",
    repository_name: "checkout-service",
    rules: [
      {
        order_index: 0,
        owner_ref: "@example-org/payments-core",
        pattern: "*",
        source_path: ".github/CODEOWNERS",
      },
      {
        order_index: 1,
        owner_ref: "@example-org/security-platform",
        pattern: "/infra/terraform/**",
        source_path: ".github/CODEOWNERS",
      },
      {
        order_index: 2,
        owner_ref: "@example-org/checkout-ops",
        pattern: "/src/payments/**",
        source_path: ".github/CODEOWNERS",
      },
      {
        order_index: 2,
        owner_ref: "@example-org/payments-core",
        pattern: "/src/payments/**",
        source_path: ".github/CODEOWNERS",
      },
    ],
  },
  {
    default_owners: ["@example-org/finance-platform"],
    effective_owner: { owner_ref: "@example-org/finance-platform", source: "codeowners" },
    has_codeowners: true,
    path_override_owners: [
      {
        order_index: 1,
        owners: ["@example-org/db-reliability"],
        pattern: "/migrations/**",
        source_path: "CODEOWNERS",
      },
    ],
    repository_id: "repository:ledger-service",
    repository_name: "ledger-service",
    rules: [
      {
        order_index: 0,
        owner_ref: "@example-org/finance-platform",
        pattern: "*",
        source_path: "CODEOWNERS",
      },
      {
        order_index: 1,
        owner_ref: "@example-org/db-reliability",
        pattern: "/migrations/**",
        source_path: "CODEOWNERS",
      },
    ],
  },
  {
    default_owners: ["@example-org/core-engineering"],
    effective_owner: { owner_ref: "@example-org/core-engineering", source: "codeowners" },
    has_codeowners: true,
    path_override_owners: [],
    repository_id: "repository:lib-common",
    repository_name: "lib-common",
    rules: [
      {
        order_index: 0,
        owner_ref: "@example-org/core-engineering",
        pattern: "*",
        source_path: ".github/CODEOWNERS",
      },
    ],
  },
  {
    default_owners: ["@example-org/payments-core"],
    effective_owner: { owner_ref: "group:default/payments-core", source: "service_catalog" },
    has_codeowners: true,
    path_override_owners: [],
    repository_id: "repository:payments-api",
    repository_name: "payments-api",
    rules: [
      {
        order_index: 0,
        owner_ref: "@example-org/payments-core",
        pattern: "*",
        source_path: ".github/CODEOWNERS",
      },
    ],
  },
];
