// api/demoDeadCodeData.ts
// Synthetic wire-faithful fixtures for /dead-code demo mode (#12806).
// Zero real org/account/repository identifiers.

export interface DemoDeadCodeCandidateWire {
  readonly ambiguity_reasons?: readonly string[];
  readonly classification: string;
  readonly decorators?: readonly string[];
  readonly docstring_clip_bytes?: number;
  readonly docstring_clipped?: boolean;
  readonly docstring_total_bytes?: number;
  readonly end_line: number;
  readonly entity_id: string;
  readonly file_path: string;
  readonly labels: readonly string[];
  readonly language: string;
  readonly name: string;
  readonly permission_hidden_consumer?: boolean;
  readonly repo_id: string;
  readonly repo_name: string;
  readonly start_line: number;
  readonly weak_incoming_method?: string;
  readonly weak_incoming_only?: boolean;
}

export interface DemoCrossRepoEvidenceWire {
  readonly ambiguous: boolean;
  readonly citation: string;
  readonly confidence: number;
  readonly confidence_label: string;
  readonly consumer_entity_id: string;
  readonly consumer_repo_id: string;
  readonly consumer_repo_name: string;
  readonly depth: number;
  readonly evidence_family: string;
  readonly generation_id: string;
  readonly generation_status: string;
  readonly observed_at: string;
  readonly reason?: string;
  readonly relationship_type: string;
  readonly resolution_method: string;
}

export interface DemoCrossRepoEntry {
  readonly bucket: "dead" | "live_by_consumer" | "unknown";
  readonly candidate: DemoDeadCodeCandidateWire;
  readonly confidence_label: string;
  readonly consumer_evidence: readonly DemoCrossRepoEvidenceWire[];
  readonly consumer_evidence_source: "entity" | "repository_boundary";
  readonly hidden_consumer_evidence_count?: number;
  readonly needs_evidence_reasons?: readonly string[];
  readonly test_only_consumers?: boolean;
}

export const DEMO_DEAD_CODE_CANDIDATES: readonly DemoDeadCodeCandidateWire[] = [
  {
    classification: "unused",
    decorators: ["deprecated"],
    end_line: 64,
    entity_id: "function:checkout-legacy-discount",
    file_path: "src/pricing/discounts.ts",
    labels: ["Function"],
    language: "typescript",
    name: "legacyDiscount",
    repo_id: "repository:checkout-service",
    repo_name: "checkout-service",
    start_line: 28,
  },
  {
    classification: "unused",
    end_line: 112,
    entity_id: "function:checkout-promo-fallback",
    file_path: "src/pricing/promos.ts",
    labels: ["Function"],
    language: "typescript",
    name: "applyLegacyPromoFallback",
    repo_id: "repository:checkout-service",
    repo_name: "checkout-service",
    start_line: 80,
  },
  {
    classification: "ambiguous",
    ambiguity_reasons: ["typescript_dead_code_precision_unvalidated"],
    end_line: 91,
    entity_id: "class:checkout-cart-serializer",
    file_path: "src/cart/legacySerializer.ts",
    labels: ["Class"],
    language: "typescript",
    name: "LegacyCartSerializer",
    repo_id: "repository:checkout-service",
    repo_name: "checkout-service",
    start_line: 14,
  },
  {
    classification: "unused",
    docstring_clip_bytes: 512,
    docstring_clipped: true,
    docstring_total_bytes: 842,
    end_line: 145,
    entity_id: "function:ledger-reconcile-v1",
    file_path: "internal/reconcile/legacy.go",
    labels: ["Function"],
    language: "go",
    name: "reconcileBatchV1",
    repo_id: "repository:ledger-service",
    repo_name: "ledger-service",
    start_line: 98,
  },
  {
    classification: "unused",
    end_line: 48,
    entity_id: "struct:ledger-audit-cursor",
    file_path: "internal/reconcile/cursor.go",
    labels: ["Struct"],
    language: "go",
    name: "legacyAuditCursor",
    repo_id: "repository:ledger-service",
    repo_name: "ledger-service",
    start_line: 19,
  },
  {
    classification: "ambiguous",
    ambiguity_reasons: ["weak_incoming_edge:repo_unique_name"],
    end_line: 82,
    entity_id: "function:payments-webhook-v1",
    file_path: "src/webhooks/legacyDispatch.ts",
    labels: ["Function"],
    language: "typescript",
    name: "dispatchLegacyWebhook",
    repo_id: "repository:payments-api",
    repo_name: "payments-api",
    start_line: 41,
    weak_incoming_method: "repo_unique_name",
    weak_incoming_only: true,
  },
  {
    classification: "unused",
    end_line: 77,
    entity_id: "trait:common-formatter",
    file_path: "src/format/LegacyFormatter.scala",
    labels: ["Trait"],
    language: "scala",
    name: "LegacyMoneyFormatter",
    repo_id: "repository:lib-common",
    repo_name: "lib-common",
    start_line: 32,
  },
  {
    classification: "ambiguous",
    ambiguity_reasons: ["permission_hidden_consumer"],
    end_line: 55,
    entity_id: "interface:common-token-adapter",
    file_path: "src/auth/TokenAdapter.ts",
    labels: ["Interface"],
    language: "typescript",
    name: "LegacyTokenAdapter",
    permission_hidden_consumer: true,
    repo_id: "repository:lib-common",
    repo_name: "lib-common",
    start_line: 18,
  },
  {
    classification: "unused",
    end_line: 39,
    entity_id: "sqlfunction:ledger-rollup-v1",
    file_path: "db/functions/rollup_v1.sql",
    labels: ["SqlFunction"],
    language: "sql",
    name: "compute_legacy_rollup",
    repo_id: "repository:ledger-service",
    repo_name: "ledger-service",
    start_line: 5,
  },
  {
    classification: "unused",
    decorators: ["experimental"],
    end_line: 109,
    entity_id: "function:payments-retry-calc",
    file_path: "app/retry/backoff.py",
    labels: ["Function"],
    language: "python",
    name: "compute_legacy_backoff",
    repo_id: "repository:payments-api",
    repo_name: "payments-api",
    start_line: 74,
  },
  {
    classification: "unused",
    end_line: 62,
    entity_id: "function:checkout-tax-round",
    file_path: "src/pricing/taxRound.ts",
    labels: ["Function"],
    language: "typescript",
    name: "roundLegacyTax",
    repo_id: "repository:checkout-service",
    repo_name: "checkout-service",
    start_line: 40,
  },
  {
    classification: "unused",
    end_line: 130,
    entity_id: "function:ledger-hash-journal",
    file_path: "internal/journal/legacyHash.go",
    labels: ["Function"],
    language: "go",
    name: "hashLegacyJournal",
    repo_id: "repository:ledger-service",
    repo_name: "ledger-service",
    start_line: 88,
  },
];

export const DEMO_SUPPRESSED_CANDIDATES: readonly (DemoDeadCodeCandidateWire & {
  readonly suppression_reasons: readonly string[];
})[] = [
  {
    classification: "excluded",
    end_line: 34,
    entity_id: "function:checkout-http-health",
    file_path: "src/routes/health.ts",
    labels: ["Function"],
    language: "typescript",
    name: "handleHealthCheck",
    repo_id: "repository:checkout-service",
    repo_name: "checkout-service",
    start_line: 12,
    suppression_reasons: ["modeled_root:http_route_handler"],
  },
  {
    classification: "excluded",
    end_line: 25,
    entity_id: "function:ledger-main",
    file_path: "cmd/ledger/main.go",
    labels: ["Function"],
    language: "go",
    name: "main",
    repo_id: "repository:ledger-service",
    repo_name: "ledger-service",
    start_line: 9,
    suppression_reasons: ["modeled_root:language_entrypoint"],
  },
];

export const DEMO_BOUNDARY_EVIDENCE: readonly DemoCrossRepoEvidenceWire[] = [
  {
    ambiguous: false,
    citation: "repo_boundary:checkout-service->payments-api",
    confidence: 0.72,
    confidence_label: "medium",
    consumer_entity_id: "module:payments-checkout-client",
    consumer_repo_id: "repository:payments-api",
    consumer_repo_name: "payments-api",
    depth: 2,
    evidence_family: "repository_boundary",
    generation_id: "gen-demo-002",
    generation_status: "active",
    observed_at: "2026-12-10T14:20:00Z",
    relationship_type: "IMPORTS_PACKAGE",
    resolution_method: "package_dependency",
  },
];

export const DEMO_CROSS_REPO_ENTRIES: readonly DemoCrossRepoEntry[] = [
  {
    bucket: "dead",
    candidate: DEMO_DEAD_CODE_CANDIDATES[0],
    confidence_label: "medium",
    consumer_evidence: [],
    consumer_evidence_source: "entity",
  },
  {
    bucket: "live_by_consumer",
    candidate: DEMO_DEAD_CODE_CANDIDATES[1],
    confidence_label: "high",
    consumer_evidence: [
      {
        ambiguous: false,
        citation: "code_reachability:payments-api/src/checkoutClient.ts:44",
        confidence: 0.94,
        confidence_label: "high",
        consumer_entity_id: "function:payments-sync-promos",
        consumer_repo_id: "repository:payments-api",
        consumer_repo_name: "payments-api",
        depth: 1,
        evidence_family: "code_reachability",
        generation_id: "gen-demo-002",
        generation_status: "active",
        observed_at: "2026-12-10T15:00:00Z",
        relationship_type: "CALLS",
        resolution_method: "resolved_import",
      },
      {
        ambiguous: false,
        citation: "code_reachability:payments-api/src/checkoutClient.ts:88",
        confidence: 0.91,
        confidence_label: "high",
        consumer_entity_id: "function:payments-reprice",
        consumer_repo_id: "repository:payments-api",
        consumer_repo_name: "payments-api",
        depth: 2,
        evidence_family: "code_reachability",
        generation_id: "gen-demo-002",
        generation_status: "active",
        observed_at: "2026-12-10T15:00:00Z",
        relationship_type: "CALLS",
        resolution_method: "resolved_import",
      },
    ],
    consumer_evidence_source: "entity",
  },
  {
    bucket: "live_by_consumer",
    candidate: DEMO_DEAD_CODE_CANDIDATES[10],
    confidence_label: "high",
    consumer_evidence: [
      {
        ambiguous: false,
        citation: "code_reachability:ledger-service/tests/tax_round_test.go:19",
        confidence: 0.9,
        confidence_label: "high",
        consumer_entity_id: "function:ledger-tax-round-test",
        consumer_repo_id: "repository:ledger-service",
        consumer_repo_name: "ledger-service",
        depth: 1,
        evidence_family: "code_reachability",
        generation_id: "gen-demo-003",
        generation_status: "active",
        observed_at: "2026-12-10T15:05:00Z",
        relationship_type: "CALLS",
        resolution_method: "resolved_import",
      },
    ],
    consumer_evidence_source: "entity",
    test_only_consumers: true,
  },
  {
    bucket: "unknown",
    candidate: DEMO_DEAD_CODE_CANDIDATES[2],
    confidence_label: "unknown",
    consumer_evidence: [],
    consumer_evidence_source: "repository_boundary",
    hidden_consumer_evidence_count: 1,
    needs_evidence_reasons: ["permission_hidden_consumer", "consumer_coverage_incomplete"],
  },
  {
    bucket: "dead",
    candidate: DEMO_DEAD_CODE_CANDIDATES[3],
    confidence_label: "medium",
    consumer_evidence: [],
    consumer_evidence_source: "entity",
  },
  {
    bucket: "dead",
    candidate: DEMO_DEAD_CODE_CANDIDATES[4],
    confidence_label: "medium",
    consumer_evidence: [],
    consumer_evidence_source: "entity",
  },
  {
    bucket: "unknown",
    candidate: DEMO_DEAD_CODE_CANDIDATES[5],
    confidence_label: "unknown",
    consumer_evidence: [],
    consumer_evidence_source: "entity",
    needs_evidence_reasons: ["consumer_coverage_incomplete"],
  },
  {
    bucket: "dead",
    candidate: DEMO_DEAD_CODE_CANDIDATES[6],
    confidence_label: "medium",
    consumer_evidence: [],
    consumer_evidence_source: "entity",
  },
  {
    bucket: "unknown",
    candidate: DEMO_DEAD_CODE_CANDIDATES[7],
    confidence_label: "unknown",
    consumer_evidence: [],
    consumer_evidence_source: "entity",
    hidden_consumer_evidence_count: 1,
    needs_evidence_reasons: ["permission_hidden_consumer"],
  },
];

export const DEMO_LANGUAGE_MATURITY: Readonly<Record<string, string>> = {
  go: "derived",
  python: "derived",
  scala: "derived",
  sql: "experimental",
  typescript: "experimental",
};

export const DEMO_EXACTNESS_BLOCKERS: Readonly<Record<string, readonly string[]>> = {
  go: ["reflection_dynamic_dispatch"],
  python: ["dynamic_import_and_eval"],
  typescript: ["typescript_dead_code_precision_unvalidated", "dynamic_module_resolution"],
};
