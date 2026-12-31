"""Exact package, fixture and path contracts for scheduled PostgreSQL proofs."""

from postgres_scheduled_contract_paths import PR_PATHS as PR_PATHS
from postgres_scheduled_preambles import GROUP_PREAMBLES

PACKAGES = {
    "completion": "github.com/eshu-hq/eshu/go/internal/storage/postgres/scope/completion",
    "reachability": "github.com/eshu-hq/eshu/go/internal/storage/postgres/code/reachability",
    "secret_lines": "github.com/eshu-hq/eshu/go/internal/storage/postgres/secret/lines",
    "crossplane": "github.com/eshu-hq/eshu/go/internal/storage/postgres/crossplane",
    "infra_inventory": "github.com/eshu-hq/eshu/go/internal/storage/postgres/infra/inventory",
    "disposable_gate": "github.com/eshu-hq/eshu/go/tools/cmd/golden-corpus-gate",
    "disposable_storage": "github.com/eshu-hq/eshu/go/internal/storage/postgres",
    "trustchain": "github.com/eshu-hq/eshu/go/internal/storage/postgres/secret/trustchain",
    "serviceevidence": "github.com/eshu-hq/eshu/go/internal/storage/postgres/serviceevidence",
    "ack_family": "github.com/eshu-hq/eshu/go/internal/storage/postgres",
    "claim": "github.com/eshu-hq/eshu/go/internal/storage/postgres",
    "liveness": "github.com/eshu-hq/eshu/go/internal/storage/postgres/recovery",
    "fanout": "github.com/eshu-hq/eshu/go/internal/storage/postgres",
    "search": "github.com/eshu-hq/eshu/go/internal/storage/postgres/search",
    "readiness_a": "github.com/eshu-hq/eshu/go/internal/storage/postgres",
    "readiness_b": "github.com/eshu-hq/eshu/go/internal/storage/postgres",
    "readiness_c": "github.com/eshu-hq/eshu/go/internal/storage/postgres",
    "container_image_retention": "github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/containerimage",
    "containerimage": "github.com/eshu-hq/eshu/go/internal/reducer/container/image/identity",
    "freshness_links_scale": "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links",
    "freshness_links_a": "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links",
    "freshness_links_b": "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links",
    "supply_chain_index": "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/chain/index",
    "search_index_retention": "github.com/eshu-hq/eshu/go/internal/storage/postgres/search/index/retention",
    "retirement_claim": "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement",
    "aws_cloud": "github.com/eshu-hq/eshu/go/internal/storage/postgres/aws/cloud",
    "clouddns": "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/dns",
    "cloudflare": "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudflare",
    "tfstate": "github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate",
    "terraform_catalog": "github.com/eshu-hq/eshu/go/internal/storage/postgres/terraform/catalog",
    "ssmhost": "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/ssmhost",
    "kubernetes_objects": "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes",
    "observability_assets": "github.com/eshu-hq/eshu/go/internal/storage/postgres/observabilityassets",
    "pagerduty_entities": "github.com/eshu-hq/eshu/go/internal/storage/postgres/pagerdutyentities",
    "cloud_posture": "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture",
    "supply_readmodel": "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel",
    "supply_fanout": "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout",
    "supply_evidence": "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence",
    "gcp_iam_readmodel": "github.com/eshu-hq/eshu/go/internal/storage/postgres/gcp/iam/readmodel",
    "vault_readmodel": "github.com/eshu-hq/eshu/go/internal/storage/postgres/vault/readmodel",
    "workitem_readmodel": "github.com/eshu-hq/eshu/go/internal/storage/postgres/workitem/readmodel",
    "alert_reconciliation_readmodel": "github.com/eshu-hq/eshu/go/internal/storage/postgres/security/alerts/reconciliation",
    "reducer_lock_session": "github.com/eshu-hq/eshu/go/internal/app/reducer/maintenance",
    # Wave 1A-L3 (#13538): the projector/reducer queue packages own the live
    # proofs that moved out of the root storage package with them.
    "claim_projector": "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector",
    "claim_intents": "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents",
    "claim_reducer": "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer",
    "liveness_projector": "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector",
    "fanout_reducer": "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer",
    "ack_family_reducer": "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer",
    "readiness_a_queue": "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer",
    "readiness_b_queue": "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer",
    "readiness_a_generation": "github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/generation",
    "readiness_b_generation": "github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/generation",
    "readiness_b_facts_impact": "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/impact",
    "readiness_b_supply_winners": "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners",
    "liveness_ingestion": "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion",
    "fanout_ingestion": "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion",
    "readiness_a_ingestion": "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion",
    "readiness_b_ingestion": "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion",
    "readiness_a_ownedpackage": "github.com/eshu-hq/eshu/go/internal/storage/postgres/ownedpackage",
    "readiness_a_relationship": "github.com/eshu-hq/eshu/go/internal/storage/postgres/relationship",
    "fanout_clouddrift": "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/drift",
    "readiness_a_cloudevidence": "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/evidence",
    "readiness_b_clouddrift": "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/drift",
    "disposable_deltaunion": "github.com/eshu-hq/eshu/go/internal/storage/postgres/deltaunion",
    "readiness_b_freshness": "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness",
    "readiness_b_liveness": "github.com/eshu-hq/eshu/go/internal/storage/postgres/liveness",
}

# #9488: the families that test ./internal/storage/postgres itself, outside
# ACK. The first one pays that package's -race test build (11.2 to 20.9 min
# measured) and the rest reuse it, so they share the scheduled-storage leg.
STORAGE_GROUPS = ("claim", "claim_projector", "claim_reducer", "liveness",
                  "liveness_projector", "liveness_ingestion", "fanout",
                  "fanout_reducer", "fanout_ingestion", "fanout_clouddrift", "search",
                  "disposable_storage", "disposable_deltaunion", "trustchain", "serviceevidence", "claim_intents")

# #12599/#12593: readiness_a/readiness_b (~340s halves, 12m each) + readiness_c
# (ifa_relationship_family_proof); retained-data mode stays manual.
READINESS_GROUPS = ("readiness_a", "readiness_b", "readiness_c",
                    "readiness_a_queue", "readiness_b_queue",
                    "readiness_a_generation", "readiness_b_generation",
                    "readiness_b_facts_impact", "readiness_b_supply_winners",
                    "readiness_a_ingestion", "readiness_b_ingestion",
                    "readiness_a_ownedpackage", "readiness_a_relationship",
                    "readiness_a_cloudevidence", "readiness_b_clouddrift",
                    "readiness_b_freshness", "readiness_b_liveness")


def readiness_envs(database: str) -> tuple[tuple[str, str], ...]:
    """Return the fairness opt-in and secondary DSNs of one readiness half."""
    dsn = f"postgres://eshu:change-me@localhost:15432/{database}?sslmode=disable"
    return (
        ("ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE", "'1'"),
        ("ESHU_POSTGRES_DSN", dsn),
        ("ESHU_DEFERRED_PARTITION_PROOF_DSN", dsn),
    )

DSNS = {
    "completion": "ESHU_POSTGRES_DSN",
    "reachability": "ESHU_POSTGRES_DSN",
    "crossplane": "ESHU_CROSSPLANE_REDRIVE_PROOF_DSN",
    "infra_inventory": "ESHU_POSTGRES_DSN",
    "ack_family": "ESHU_POSTGRES_TEST_DSN",
    "claim_projector": "ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN",
    "claim_intents": "ESHU_POSTGRES_DSN",
    "claim_reducer": "ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN",
    "liveness_projector": "ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN",
    "fanout_reducer": "ESHU_POSTGRES_DSN",
    "ack_family_reducer": "ESHU_POSTGRES_TEST_DSN",
    "readiness_a_queue": "ESHU_REDUCER_FAIRNESS_PROOF_DSN",
    "readiness_b_queue": "ESHU_REDUCER_FAIRNESS_PROOF_DSN",
    "readiness_a_generation": "ESHU_REDUCER_FAIRNESS_PROOF_DSN",
    "readiness_b_generation": "ESHU_REDUCER_FAIRNESS_PROOF_DSN",
    "readiness_b_facts_impact": "ESHU_REDUCER_FAIRNESS_PROOF_DSN",
    "readiness_b_supply_winners": "ESHU_REDUCER_FAIRNESS_PROOF_DSN",
    "liveness_ingestion": "ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN",
    "fanout_ingestion": "ESHU_POSTGRES_DSN",
    "readiness_a_ingestion": "ESHU_REDUCER_FAIRNESS_PROOF_DSN",
    "readiness_b_ingestion": "ESHU_REDUCER_FAIRNESS_PROOF_DSN",
    "readiness_a_ownedpackage": "ESHU_REDUCER_FAIRNESS_PROOF_DSN",
    "readiness_a_relationship": "ESHU_REDUCER_FAIRNESS_PROOF_DSN",
    "fanout_clouddrift": "ESHU_POSTGRES_DSN",
    "readiness_a_cloudevidence": "ESHU_REDUCER_FAIRNESS_PROOF_DSN",
    "readiness_b_clouddrift": "ESHU_REDUCER_FAIRNESS_PROOF_DSN",
    "readiness_b_freshness": "ESHU_REDUCER_FAIRNESS_PROOF_DSN",
    "readiness_b_liveness": "ESHU_REDUCER_FAIRNESS_PROOF_DSN",
    "claim": "ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN",
    "liveness": "ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN",
    "fanout": "ESHU_POSTGRES_DSN",
    "search": "ESHU_POSTGRES_DSN",
    "readiness_a": "ESHU_REDUCER_FAIRNESS_PROOF_DSN",
    "readiness_b": "ESHU_REDUCER_FAIRNESS_PROOF_DSN",
    "readiness_c": "ESHU_REDUCER_FAIRNESS_PROOF_DSN",
    "container_image_retention": "ESHU_POSTGRES_DSN",
    "containerimage": "ESHU_POSTGRES_DSN",
    "freshness_links_scale": "ESHU_POSTGRES_TEST_DSN",
    "freshness_links_a": "ESHU_POSTGRES_TEST_DSN",
    "freshness_links_b": "ESHU_POSTGRES_TEST_DSN",
    "supply_chain_index": "ESHU_POSTGRES_DSN",
    "search_index_retention": "ESHU_POSTGRES_DSN",
    "retirement_claim": "ESHU_POSTGRES_DSN",
    "aws_cloud": "ESHU_AWS_CLOUD_STORE_PROOF_DSN",
    "clouddns": "ESHU_CLOUD_DNS_STORE_PROOF_DSN",
    "cloudflare": "ESHU_CLOUDFLARE_STORE_PROOF_DSN",
    "tfstate": "ESHU_POSTGRES_DSN",
    "terraform_catalog": "ESHU_TERRAFORM_CATALOG_PROOF_DSN",
    "ssmhost": "ESHU_SSM_HOST_STORE_PROOF_DSN",
    "kubernetes_objects": "ESHU_KUBERNETES_LIVE_OBJECTS_STORE_PROOF_DSN",
    "observability_assets": "ESHU_OBSERVABILITY_ASSETS_STORE_PROOF_DSN",
    "pagerduty_entities": "ESHU_PAGERDUTY_ENTITIES_STORE_PROOF_DSN",
    "cloud_posture": "ESHU_CLOUD_POSTURE_STORE_PROOF_DSN",
    "supply_readmodel": "ESHU_SUPPLY_CHAIN_READ_MODELS_STORE_PROOF_DSN",
    "supply_fanout": "ESHU_POSTGRES_DSN",
    "supply_evidence": "ESHU_POSTGRES_DSN",
    "gcp_iam_readmodel": "ESHU_GCP_IAM_BINDINGS_READ_MODEL_PROOF_DSN",
    "vault_readmodel": "ESHU_VAULT_INVENTORY_READ_MODEL_PROOF_DSN",
    "workitem_readmodel": "ESHU_WORK_ITEMS_READ_MODEL_PROOF_DSN",
    "alert_reconciliation_readmodel": "ESHU_SECURITY_ALERT_RECONCILIATION_STORE_PROOF_DSN",
}

# #12262: the goal 5 current-state read model proof groups in the bulk leg.
# Each opts in to its disposable clone with the DISPOSABLE twin of its DSN env.
READ_MODEL_PROOF_GROUPS = ("gcp_iam_readmodel", "vault_readmodel", "workitem_readmodel", "alert_reconciliation_readmodel")
READ_MODEL_PROOF_STEPS = tuple(
    step for group in READ_MODEL_PROOF_GROUPS
    for step in (f"Create fresh {group} database", f"Run {group} proofs")
)
READ_MODEL_PROOF_ENVS = {
    group: ((DSNS[group].removesuffix("_DSN") + "_DISPOSABLE", "'1'"),)
    for group in READ_MODEL_PROOF_GROUPS
}

DATABASES = {
    "completion": "eshu_completion_scheduled",
    "reachability": "eshu_reachability_scheduled",
    "crossplane": "eshu_crossplane_scheduled",
    "infra_inventory": "eshu_inventory_scheduled",
    "ack_family": "eshu_ack_scheduled",
    "claim_projector": "eshu_claim_projector_scheduled",
    "claim_intents": "eshu_claim_intents_scheduled",
    "claim_reducer": "eshu_claim_reducer_scheduled",
    "liveness_projector": "eshu_liveness_projector_scheduled",
    "fanout_reducer": "eshu_fanout_reducer_scheduled",
    "ack_family_reducer": "eshu_ack_reducer_scheduled",
    "readiness_a_queue": "eshu_readiness_a_queue_scheduled",
    "readiness_b_queue": "eshu_readiness_b_queue_scheduled",
    "readiness_a_generation": "eshu_readiness_a_generation_scheduled",
    "readiness_b_generation": "eshu_readiness_b_generation_scheduled",
    "readiness_b_facts_impact": "eshu_readiness_b_facts_impact_scheduled",
    "readiness_b_supply_winners": "eshu_readiness_b_supply_winners_scheduled",
    "liveness_ingestion": "eshu_liveness_ingestion_scheduled",
    "fanout_ingestion": "eshu_fanout_ingestion_scheduled",
    "readiness_a_ingestion": "eshu_readiness_a_ingestion_scheduled",
    "readiness_b_ingestion": "eshu_readiness_b_ingestion_scheduled",
    "readiness_a_ownedpackage": "eshu_readiness_a_ownedpackage_scheduled",
    "readiness_a_relationship": "eshu_readiness_a_relationship_scheduled",
    "fanout_clouddrift": "eshu_fanout_clouddrift_scheduled",
    "readiness_a_cloudevidence": "eshu_readiness_a_cloudevidence_scheduled",
    "readiness_b_clouddrift": "eshu_readiness_b_clouddrift_scheduled",
    "readiness_b_freshness": "eshu_readiness_b_freshness_scheduled",
    "readiness_b_liveness": "eshu_readiness_b_liveness_scheduled",
    "claim": "eshu_claim_scheduled",
    "liveness": "eshu_liveness_scheduled",
    "fanout": "eshu_fanout_scheduled",
    "search": "eshu_search_scheduled",
    "readiness_a": "eshu_readiness_a_scheduled",
    "readiness_b": "eshu_readiness_b_scheduled",
    # #12593: the relationship-family local proof's dedicated database name.
    "readiness_c": "ifa_relationship_family_proof",
    "container_image_retention": "eshu_container_image_retention_scheduled",
    "containerimage": "eshu_containerimage_scheduled",
    "freshness_links_scale": "eshu_freshness_scheduled",
    "freshness_links_a": "eshu_freshness_a",
    "freshness_links_b": "eshu_freshness_b",
    "supply_chain_index": "eshu_supply_chain_index_scheduled",
    "search_index_retention": "eshu_search_index_retention_scheduled",
    "retirement_claim": "eshu_retirement_claim_scheduled",
    "aws_cloud": "eshu_aws_cloud_scheduled",
    "clouddns": "eshu_clouddns_scheduled",
    "cloudflare": "eshu_cloudflare_scheduled",
    "tfstate": "eshu_tfstate_scheduled",
    "terraform_catalog": "eshu_terraform_catalog_scheduled",
    "ssmhost": "eshu_ssmhost_scheduled",
    "kubernetes_objects": "eshu_kubernetes_objects_scheduled",
    "observability_assets": "eshu_observability_assets_scheduled",
    "pagerduty_entities": "eshu_pagerduty_entities_scheduled",
    "cloud_posture": "eshu_cloud_posture_scheduled",
    "supply_readmodel": "eshu_supply_readmodel_scheduled",
    "supply_fanout": "eshu_supply_fanout_scheduled",
    "supply_evidence": "eshu_supply_evidence_scheduled",
    "gcp_iam_readmodel": "eshu_gcp_iam_readmodel_scheduled",
    "vault_readmodel": "eshu_vault_readmodel_scheduled",
    "workitem_readmodel": "eshu_workitem_readmodel_scheduled",
    "alert_reconciliation_readmodel": "eshu_alert_reconciliation_readmodel_scheduled",
}

ADMIN_ENVS = {
    "secret_lines": ("ESHU_TEST_CONTENT_INDEX_POSTGRES",),
    "disposable_gate": (
        "ESHU_TEST_DRAIN_RESIDUAL_POSTGRES",
    ),
    "disposable_storage": (
        "ESHU_TEST_CONTENT_INDEX_POSTGRES",
        "ESHU_TEST_SUPPLY_CHAIN_RUNTIME_INDEX_POSTGRES",
    ),
    "disposable_deltaunion": ("ESHU_TEST_DELTA_UNION_POSTGRES",),
    "trustchain": ("ESHU_TEST_SECRETS_IAM_EXPANSION_POSTGRES",),
    "serviceevidence": ("ESHU_TEST_WORKLOAD_PROBE_POSTGRES",),
    "reducer_lock_session": ("ESHU_TEST_REDUCER_LOCK_SESSION_POSTGRES",),
}


IMAGE = (
    "ghcr.io/eshu-hq/ci-postgres-alpine@sha256:"
    "0115267ab5a509022df9319c77be365cef335adb71556c75f60f5360ee247e71"
)

# Monotonic non-shrinkage floors: adding new proofs passes with zero churn;
# consistently deleting a reviewed proof from both Go source and its JSON
# fragment fails closed in verify_inventory.
# Wave 1A-L3 queue-package groups: labels, timeouts, extra envs, and workflow
# step names for the seven groups the queue extraction enrolled. They live
# here because postgres_scheduled_runner.py and postgres_scheduled_workflow.py
# both sit at the tooling line cap.
GROUP_LABELS = {
    "crossplane": "Crossplane", "infra_inventory": "inventory", "ack_family": "ACK",
    "freshness_links_scale": "freshness scale", "freshness_links_a": "freshness chunk A",
    "freshness_links_b": "freshness chunk B", "readiness_a": "readiness A",
    "readiness_b": "readiness B", "readiness_c": "readiness C",
    "ack_family_reducer": "ACK reducer queue", "claim_projector": "claim projector queue",
    "claim_reducer": "claim reducer queue", "fanout_reducer": "fanout reducer queue",
    "claim_intents": "claim intents",
    "liveness_projector": "liveness projector queue",
    "readiness_a_queue": "readiness A queue", "readiness_b_queue": "readiness B queue",
    "readiness_a_generation": "readiness A generation", "readiness_b_generation": "readiness B generation",
    "readiness_b_facts_impact": "readiness B facts impact", "readiness_b_supply_winners": "readiness B supply winners",
    "liveness_ingestion": "liveness ingestion", "fanout_ingestion": "fanout ingestion",
    "readiness_a_ingestion": "readiness A ingestion", "readiness_b_ingestion": "readiness B ingestion",
    "readiness_a_ownedpackage": "readiness A ownedpackage",
    "readiness_a_relationship": "readiness A relationship",
    "fanout_clouddrift": "fanout clouddrift",
    "readiness_a_cloudevidence": "readiness A cloudevidence",
    "readiness_b_clouddrift": "readiness B clouddrift",
    "disposable_deltaunion": "disposable deltaunion",
    "readiness_b_freshness": "readiness B freshness",
    "readiness_b_liveness": "readiness B liveness",
}
BULK_GROUP_TIMEOUTS = {"secret_lines": "8m", "crossplane": "7m", "infra_inventory": "7m"}
QUEUE_GROUP_TIMEOUTS = {"claim_projector": "15m", "claim_reducer": "10m", "ack_family_reducer": "10m",
                        "fanout_ingestion": "15m", "fanout_clouddrift": "15m",
                        "disposable_deltaunion": "10m",
                        "readiness_a_queue": "12m", "readiness_b_queue": "12m",
                        "readiness_a_generation": "12m", "readiness_b_generation": "12m",
                        "readiness_b_facts_impact": "12m", "readiness_b_supply_winners": "12m",
                        "readiness_a_ingestion": "12m", "readiness_b_ingestion": "12m",
                        "readiness_a_ownedpackage": "12m", "readiness_a_relationship": "12m",
                        "readiness_a_cloudevidence": "12m", "readiness_b_clouddrift": "12m",
                        "readiness_b_freshness": "12m",
                        "readiness_b_liveness": "12m"}
QUEUE_ACK_STEPS = ("Create fresh ACK reducer queue database",
                   "Run ACK reducer queue proofs", "Upload ACK reducer queue proof stream")
QUEUE_STORAGE_STEPS = (
    "Create fresh claim projector queue database", "Run claim projector queue proofs",
    "Create fresh claim reducer queue database", "Run claim reducer queue proofs",
    "Create fresh liveness projector queue database", "Run liveness projector queue proofs",
    "Create fresh fanout reducer queue database", "Run fanout reducer queue proofs")
INGESTION_STORAGE_STEPS = (
    "Create fresh liveness ingestion database", "Run liveness ingestion proofs",
    "Create fresh fanout ingestion database", "Run fanout ingestion proofs",
    "Create fresh fanout clouddrift database", "Run fanout clouddrift proofs")
QUEUE_READINESS_STEPS = (
    "Create fresh readiness A queue database", "Run readiness A queue proofs",
    "Create fresh readiness B queue database", "Run readiness B queue proofs")
GENERATION_READINESS_STEPS = (
    "Create fresh readiness A generation database", "Run readiness A generation proofs",
    "Create fresh readiness B generation database", "Run readiness B generation proofs",
    "Create fresh readiness B facts impact database", "Run readiness B facts impact proofs",
    "Create fresh readiness B supply winners database", "Run readiness B supply winners proofs",
    "Create fresh readiness A ingestion database", "Run readiness A ingestion proofs",
    "Create fresh readiness B ingestion database", "Run readiness B ingestion proofs",
    "Create fresh readiness A ownedpackage database", "Run readiness A ownedpackage proofs",
    "Create fresh readiness A relationship database", "Run readiness A relationship proofs",
    "Create fresh readiness A cloudevidence database", "Run readiness A cloudevidence proofs",
    "Create fresh readiness B clouddrift database", "Run readiness B clouddrift proofs",
    "Create fresh readiness B freshness database", "Run readiness B freshness proofs",
    "Create fresh readiness B liveness database", "Run readiness B liveness proofs")

MIN_GROUP_COUNTS: dict[str, tuple[int, int]] = {
    "completion": (1, 1),
    "reachability": (1, 6),
    "secret_lines": (10, 30),
    "crossplane": (5, 9),
    "infra_inventory": (17, 30),
    "disposable_gate": (1, 1),
    "disposable_storage": (3, 6),
    "trustchain": (2, 2),
    "serviceevidence": (1, 3),
    "ack_family": (17, 36),  # Wave 2A retired pre-529 triggers; Wave 1A-L3 moved 2 files / 6 tests to ack_family_reducer
    "ack_family_reducer": (2, 6),
    "claim_projector": (14, 30),
    "claim_intents": (2, 2),
    "claim_reducer": (2, 2),
    "liveness_projector": (6, 20),
    "fanout_reducer": (2, 2),
    "readiness_a_queue": (2, 3),
    "readiness_b_queue": (2, 7),
    "readiness_a_generation": (1, 2),
    "readiness_b_generation": (1, 4),
    "readiness_b_facts_impact": (2, 4),
    "readiness_b_supply_winners": (1, 5),
    "liveness_ingestion": (3, 16),
    "fanout_ingestion": (2, 2),
    "readiness_a_ingestion": (1, 2),
    "readiness_b_ingestion": (5, 6),
    "readiness_a_ownedpackage": (1, 1),
    "readiness_a_relationship": (2, 7),
    "fanout_clouddrift": (2, 5),
    "readiness_a_cloudevidence": (1, 3),
    "readiness_b_clouddrift": (1, 3),
    "disposable_deltaunion": (1, 2),
    "readiness_b_freshness": (2, 3),
    "readiness_b_liveness": (2, 5),
    "claim": (13, 36),
    "liveness": (1, 2),
    "fanout": (3, 3),
    "search": (5, 8),
    "readiness_a": (5, 8),
    "readiness_b": (5, 8),
    "readiness_c": (2, 2),
    "container_image_retention": (2, 3),
    "containerimage": (8, 15),
    "freshness_links_scale": (4, 4),
    "freshness_links_a": (10, 35),
    "freshness_links_b": (9, 21),
    "supply_chain_index": (3, 11), "search_index_retention": (1, 4), "retirement_claim": (3, 8),
    "aws_cloud": (1, 3),
    "clouddns": (1, 2),
    "cloudflare": (1, 2),
    "tfstate": (2, 2),
    "terraform_catalog": (1, 2),
    "ssmhost": (1, 1),
    "kubernetes_objects": (1, 7),
    "observability_assets": (1, 3),
    "pagerduty_entities": (1, 2),
    "cloud_posture": (1, 2),
    "supply_readmodel": (2, 5),
    "supply_fanout": (2, 3),
    "supply_evidence": (2, 7),
    "gcp_iam_readmodel": (2, 4),
    "vault_readmodel": (1, 3),
    "workitem_readmodel": (1, 3),
    "alert_reconciliation_readmodel": (1, 1),
    "reducer_lock_session": (1, 1),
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
