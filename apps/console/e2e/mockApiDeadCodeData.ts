// mockApiDeadCodeData.ts — Wire-faithful synthetic fixtures for Playwright E2E
// /dead-code workbench routes (#12806). Zero real org/account/repo identifiers.

export interface MockDeadCodeCandidate {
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

export interface MockCrossRepoEvidence {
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
  readonly relationship_type: string;
  readonly resolution_method: string;
}

export interface MockCrossRepoEntry {
  readonly bucket: "dead" | "live_by_consumer" | "unknown";
  readonly candidate: MockDeadCodeCandidate;
  readonly confidence_label: string;
  readonly consumer_evidence: readonly MockCrossRepoEvidence[];
  readonly consumer_evidence_source: "entity" | "repository_boundary";
  readonly hidden_consumer_evidence_count?: number;
  readonly needs_evidence_reasons?: readonly string[];
  readonly test_only_consumers?: boolean;
}

export const MOCK_DEAD_CODE_CANDIDATES: readonly MockDeadCodeCandidate[] = [
  {
    classification: "unused",
    decorators: ["deprecated"],
    end_line: 64,
    entity_id: "content-entity:legacy-discount",
    file_path: "src/discounts.ts",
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
    entity_id: "content-entity:promo-fallback",
    file_path: "src/promos.ts",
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
    entity_id: "content-entity:cart-serializer",
    file_path: "src/cart/serializer.ts",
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
    docstring_total_bytes: 790,
    end_line: 145,
    entity_id: "content-entity:ledger-reconcile-v1",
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
    entity_id: "content-entity:ledger-audit-cursor",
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
    entity_id: "content-entity:payments-webhook-v1",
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
    entity_id: "content-entity:common-formatter",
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
    entity_id: "content-entity:common-token-adapter",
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
    entity_id: "content-entity:ledger-rollup-v1",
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
    entity_id: "content-entity:payments-retry-calc",
    file_path: "app/retry/backoff.py",
    labels: ["Function"],
    language: "python",
    name: "compute_legacy_backoff",
    repo_id: "repository:payments-api",
    repo_name: "payments-api",
    start_line: 74,
  },
];

export const MOCK_SUPPRESSED_CANDIDATES: readonly (MockDeadCodeCandidate & {
  readonly suppression_reasons: readonly string[];
})[] = [
  {
    classification: "excluded",
    end_line: 34,
    entity_id: "content-entity:checkout-health",
    file_path: "src/routes/health.ts",
    labels: ["Function"],
    language: "typescript",
    name: "handleHealthCheck",
    repo_id: "repository:checkout-service",
    repo_name: "checkout-service",
    start_line: 12,
    suppression_reasons: ["modeled_root:http_route_handler"],
  },
];

export const MOCK_BOUNDARY_EVIDENCE: readonly MockCrossRepoEvidence[] = [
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
    generation_id: "gen-e2e-002",
    generation_status: "active",
    observed_at: "2026-12-10T14:20:00Z",
    relationship_type: "IMPORTS_PACKAGE",
    resolution_method: "package_dependency",
  },
];

export const MOCK_CROSS_REPO_ENTRIES: readonly MockCrossRepoEntry[] = [
  {
    bucket: "dead",
    candidate: MOCK_DEAD_CODE_CANDIDATES[0],
    confidence_label: "medium",
    consumer_evidence: [],
    consumer_evidence_source: "entity",
  },
  {
    bucket: "live_by_consumer",
    candidate: MOCK_DEAD_CODE_CANDIDATES[1],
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
        generation_id: "gen-e2e-002",
        generation_status: "active",
        observed_at: "2026-12-10T15:00:00Z",
        relationship_type: "CALLS",
        resolution_method: "resolved_import",
      },
    ],
    consumer_evidence_source: "entity",
  },
  {
    bucket: "unknown",
    candidate: MOCK_DEAD_CODE_CANDIDATES[2],
    confidence_label: "unknown",
    consumer_evidence: [],
    consumer_evidence_source: "repository_boundary",
    hidden_consumer_evidence_count: 1,
    needs_evidence_reasons: ["permission_hidden_consumer"],
  },
  {
    bucket: "dead",
    candidate: MOCK_DEAD_CODE_CANDIDATES[3],
    confidence_label: "medium",
    consumer_evidence: [],
    consumer_evidence_source: "entity",
  },
  {
    bucket: "live_by_consumer",
    candidate: MOCK_DEAD_CODE_CANDIDATES[5],
    confidence_label: "high",
    consumer_evidence: [
      {
        ambiguous: false,
        citation: "code_reachability:checkout-service/tests/webhook.test.ts:12",
        confidence: 0.9,
        confidence_label: "high",
        consumer_entity_id: "function:checkout-webhook-test",
        consumer_repo_id: "repository:checkout-service",
        consumer_repo_name: "checkout-service",
        depth: 1,
        evidence_family: "code_reachability",
        generation_id: "gen-e2e-001",
        generation_status: "active",
        observed_at: "2026-12-10T15:05:00Z",
        relationship_type: "CALLS",
        resolution_method: "resolved_import",
      },
    ],
    consumer_evidence_source: "entity",
    test_only_consumers: true,
  },
];

export const MOCK_LANGUAGE_MATURITY: Readonly<Record<string, string>> = {
  go: "derived",
  python: "derived",
  scala: "derived",
  sql: "experimental",
  typescript: "experimental",
};

export const MOCK_EXACTNESS_BLOCKERS: Readonly<Record<string, readonly string[]>> = {
  go: ["reflection_dynamic_dispatch"],
  typescript: ["typescript_dead_code_precision_unvalidated"],
};
