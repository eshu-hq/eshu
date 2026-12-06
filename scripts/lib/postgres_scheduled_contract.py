"""Exact package, fixture and path contracts for scheduled PostgreSQL proofs."""

PACKAGES = {
    "admin": "github.com/eshu-hq/eshu/go/internal/query/admin",
    "completion": "github.com/eshu-hq/eshu/go/internal/storage/postgres/scope/completion",
    "reachability": "github.com/eshu-hq/eshu/go/internal/storage/postgres/code/reachability",
    "secret_lines": "github.com/eshu-hq/eshu/go/internal/storage/postgres/secret/lines",
    "crossplane": "github.com/eshu-hq/eshu/go/internal/storage/postgres/crossplane",
    "infra_inventory": "github.com/eshu-hq/eshu/go/internal/storage/postgres/infra/inventory",
    "disposable_gate": "github.com/eshu-hq/eshu/go/cmd/golden-corpus-gate",
    "disposable_query": "github.com/eshu-hq/eshu/go/internal/query",
    "disposable_storage": "github.com/eshu-hq/eshu/go/internal/storage/postgres",
    "ack_family": "github.com/eshu-hq/eshu/go/internal/storage/postgres",
    "claim": "github.com/eshu-hq/eshu/go/internal/storage/postgres",
    "liveness": "github.com/eshu-hq/eshu/go/internal/storage/postgres",
    "fanout": "github.com/eshu-hq/eshu/go/internal/storage/postgres",
    "search": "github.com/eshu-hq/eshu/go/internal/storage/postgres",
    "readiness": "github.com/eshu-hq/eshu/go/internal/storage/postgres",
    "container_image_retention": "github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/containerimage",
    "containerimage": "github.com/eshu-hq/eshu/go/internal/reducer/containerimage",
    "freshness_links_scale": "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links",
    "freshness_links_a": "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links",
    "freshness_links_b": "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links",
    "supply_chain_index": "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/chain/index",
    "search_index_retention": "github.com/eshu-hq/eshu/go/internal/storage/postgres/search/index/retention"
}

# #9488: the families that test ./internal/storage/postgres itself, outside
# ACK. The first one pays that package's -race test build (11.2 to 20.9 min
# measured) and the rest reuse it, so they share the scheduled-storage leg.
STORAGE_GROUPS = (
    "claim", "liveness", "fanout", "search", "readiness", "disposable_storage",
)

DSNS = {
    "admin": "ESHU_POSTGRES_DSN",
    "completion": "ESHU_POSTGRES_DSN",
    "reachability": "ESHU_POSTGRES_DSN",
    "crossplane": "ESHU_CROSSPLANE_REDRIVE_PROOF_DSN",
    "infra_inventory": "ESHU_POSTGRES_DSN",
    "ack_family": "ESHU_POSTGRES_TEST_DSN",
    "claim": "ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN",
    "liveness": "ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN",
    "fanout": "ESHU_POSTGRES_DSN",
    "search": "ESHU_POSTGRES_DSN",
    "readiness": "ESHU_REDUCER_FAIRNESS_PROOF_DSN",
    "container_image_retention": "ESHU_POSTGRES_DSN",
    "containerimage": "ESHU_POSTGRES_DSN",
    "freshness_links_scale": "ESHU_POSTGRES_TEST_DSN",
    "freshness_links_a": "ESHU_POSTGRES_TEST_DSN",
    "freshness_links_b": "ESHU_POSTGRES_TEST_DSN",
    "supply_chain_index": "ESHU_POSTGRES_DSN",
    "search_index_retention": "ESHU_POSTGRES_DSN"
}

DATABASES = {
    "admin": "eshu_admin_scheduled",
    "completion": "eshu_completion_scheduled",
    "reachability": "eshu_reachability_scheduled",
    "crossplane": "eshu_crossplane_scheduled",
    "infra_inventory": "eshu_inventory_scheduled",
    "ack_family": "eshu_ack_scheduled",
    "claim": "eshu_claim_scheduled",
    "liveness": "eshu_liveness_scheduled",
    "fanout": "eshu_fanout_scheduled",
    "search": "eshu_search_scheduled",
    "readiness": "eshu_readiness_scheduled",
    "container_image_retention": "eshu_container_image_retention_scheduled",
    "containerimage": "eshu_containerimage_scheduled",
    "freshness_links_scale": "eshu_freshness_scheduled",
    "freshness_links_a": "eshu_freshness_a",
    "freshness_links_b": "eshu_freshness_b",
    "supply_chain_index": "eshu_supply_chain_index_scheduled",
    "search_index_retention": "eshu_search_index_retention_scheduled"
}

ADMIN_ENVS = {
    "secret_lines": ("ESHU_TEST_CONTENT_INDEX_POSTGRES",),
    "disposable_gate": (
        "ESHU_TEST_DRAIN_RESIDUAL_POSTGRES",
    ),
    "disposable_query": (
        "ESHU_TEST_CONTENT_INDEX_POSTGRES",
        "ESHU_TEST_DOCUMENTATION_INDEX_POSTGRES",
    ),
    "disposable_storage": (
        "ESHU_TEST_CONTENT_INDEX_POSTGRES",
        "ESHU_TEST_SUPPLY_CHAIN_RUNTIME_INDEX_POSTGRES",
        "ESHU_TEST_WORKLOAD_PROBE_POSTGRES",
    ),
}


IMAGE = (
    "ghcr.io/eshu-hq/ci-postgres-alpine@sha256:"
    "0115267ab5a509022df9319c77be365cef335adb71556c75f60f5360ee247e71"
)

# Monotonic non-shrinkage floors: adding new proofs passes with zero churn;
# consistently deleting a reviewed proof from both Go source and its JSON
# fragment fails closed in verify_inventory.
MIN_GROUP_COUNTS: dict[str, tuple[int, int]] = {
    "admin": (6, 8),
    "completion": (1, 1),
    "reachability": (1, 6),
    "secret_lines": (10, 30),
    "crossplane": (5, 9),
    "infra_inventory": (21, 36),
    "disposable_gate": (1, 1),
    "disposable_query": (9, 9),
    "disposable_storage": (5, 8),
    "ack_family": (22, 46),
    "claim": (13, 36),
    "liveness": (7, 18),
    "fanout": (3, 3),
    "search": (5, 8),
    "readiness": (5, 8),
    "container_image_retention": (2, 3),
    "containerimage": (8, 15),
    "freshness_links_scale": (4, 4),
    "freshness_links_a": (10, 35),
    "freshness_links_b": (9, 21),
    "supply_chain_index": (3, 11),
    "search_index_retention": (1, 4),
}

EXPECTED_POSTGRES_SERVICE = [
    "      postgres:",
    f"        image: {IMAGE}",
    "        env:",
    "          POSTGRES_DB: eshu",
    "          POSTGRES_USER: eshu",
    "          POSTGRES_PASSWORD: change-me",
    "        ports:",
    "          - 15432:5432",
    "        options: >-",
    '          --health-cmd "pg_isready -U eshu -d eshu"',
    "          --health-interval 5s",
    "          --health-timeout 5s",
    "          --health-retries 20",
]

PR_PATHS = {
    ".github/actions/postgres-scheduled-bulk/action.yml",
    ".github/actions/postgres-scheduled-storage/action.yml",
    ".github/workflows/postgres-scheduled-live.yml",
    "go/internal/storage/postgres/freshness/links/testdata/7127-ledger-retention-timing.sh",
    "go/internal/storage/postgres/freshness/links/testdata/7127-link-writer-fixture.sql",
    "go/internal/storage/postgres/freshness/links/testdata/7127-link-writer-scale.py",
    "go/cmd/golden-corpus-gate/testdata/**",
    "go/go.mod",
    "go/go.sum",
    "go/internal/storage/postgres/schema*.go",
    "go/internal/storage/postgres/migrations/**",
    "go/internal/storage/postgres/migrations/001_ingestion_scopes.sql",
    "go/internal/storage/postgres/migrations/002_scope_generations.sql",
    "go/internal/storage/postgres/migrations/003_fact_records.sql",
    "go/internal/storage/postgres/migrations/136_changed_since_link_ledger.sql",
    # #11185: the projector queue, Ack journal, and activation code, their harnesses and tests.
    "go/internal/storage/postgres/activation/*.go",
    "go/internal/storage/postgres/freshness/links/*.go",
    "go/internal/storage/postgres/generation_retention*.go",
    "go/internal/storage/postgres/projector_queue*.go",
    "go/internal/query/*fixture*test.go",
    "go/internal/query/testdata/**",
    "go/internal/reducer/containerimage/*.go",
    "go/internal/reducer/crossrepo/*.go",
    "go/internal/reducer/factload/candidate_probe.go",
    "go/internal/reducer/maintenance/backstop/*.go",
    "go/internal/storage/postgres/*fixture*test.go",
    "go/internal/storage/postgres/ack_supersession_assertions_test.go",
    "go/internal/storage/postgres/aws_cloud_runtime_drift_findings.go",
    "go/internal/storage/postgres/aws_cloud_runtime_drift_selectors.go",
    "go/internal/storage/postgres/backfill/argocd_scope_index*.go",
    "go/internal/storage/postgres/backfill/targeted/*.go",
    "go/internal/storage/postgres/catalog_rollup_fact_kind_capture_live_helpers_test.go",
    "go/internal/storage/postgres/crossplane/testdata/**",
    "go/internal/storage/postgres/infra/inventory/testdata/**",
    "go/internal/storage/postgres/ingestion_backfill_partition_memo_proof_helpers_test.go",
    "go/internal/storage/postgres/projector_queue_supersession_live_test.go",
    "go/internal/storage/postgres/queue_observer_test.go",
    "go/internal/storage/postgres/reducer_queue_cross_scope_readiness_gate_coverage_test.go",
    "go/internal/storage/postgres/reducer_queue_domain_fairness_live_test.go",
    "go/internal/storage/postgres/reducer_queue_supersede_readiness_test.go",
    "go/internal/storage/postgres/relationship_backstop_store.go",
    "go/internal/storage/postgres/relationship_store_completion_wake.go",
    "go/internal/storage/postgres/repository_freshness_sql.go",
    "go/internal/storage/postgres/repository_retirement*.go",
    "go/internal/storage/postgres/retention/statements/*.go",
    "go/internal/storage/postgres/search/index/retention/*.go",
    "go/internal/storage/postgres/supply/chain/index/*.go",
    "go/internal/storage/postgres/testdata/**",
    "go/internal/storage/postgres/workload_candidate_precondition.go",
    "go/internal/storage/postgres/workload_candidate_precondition_corpus_test.go",
    "go/internal/testutil/postgresproof/**",
    "scripts/ci/go-mod-download-retry.sh",
    "scripts/lib/live_tests_registry.py",
    "scripts/lib/postgres_scheduled_actions.py",
    "scripts/lib/postgres_scheduled_artifacts.py",
    "scripts/lib/postgres_scheduled_contract.py",
    "scripts/lib/postgres_scheduled_fragments.py",
    "scripts/lib/postgres_scheduled_inventory.d/**",
    "scripts/lib/postgres_scheduled_inventory.json",
    "scripts/lib/postgres_scheduled_manifest.py",
    "scripts/lib/postgres_scheduled_matrix.py",
    "scripts/lib/postgres_scheduled_runner.py",
    "scripts/lib/postgres_scheduled_workflow.py",
    "scripts/lib/reducer_contention_events.py",
    "scripts/lib/verify-live-tests-ledger.py",
    "scripts/test-postgres-scheduled-contract.py",
    "scripts/test-postgres-scheduled-fragments.py",
    "scripts/test-postgres-scheduled-ledger-policy.py",
    "scripts/test-postgres-scheduled-matrix.py",
    "scripts/test-postgres-scheduled-rerun.py",
    "scripts/test-postgres-scheduled-runner.py",
    "scripts/test-postgres-scheduled-workflow.py",
    "scripts/test-verify-live-tests-ledger.sh",
    "scripts/verify-live-tests-ledger.sh",
    "specs/ci-gates.d/gates-09.yaml",
    "specs/ci-gates.v1.yaml",
    "specs/ci-pr-workflows.d/postgres-scheduled-live.yml",
    "specs/live-tests.d/**",
    "specs/live-tests.v1.yaml",
}
