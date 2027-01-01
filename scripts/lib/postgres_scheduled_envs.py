#!/usr/bin/env python3
"""Per-group extra env pins for the scheduled PostgreSQL proof steps.

Split out of postgres_scheduled_workflow.py (Wave 1A-L4) so the workflow
module stays under the 500-line cap; postgres_scheduled_workflow imports
GROUP_EXTRA_ENVS from here.
"""

from postgres_scheduled_contract import READ_MODEL_PROOF_ENVS, readiness_envs


def _claim_extra_envs(database: str) -> tuple[tuple[str, str], ...]:
    dsn = f"postgres://eshu:change-me@localhost:15432/{database}?sslmode=disable"
    return (("ESHU_SHARED_PROJECTION_HEARTBEAT_PROOF_DSN", dsn),
            ("ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DISPOSABLE", "'1'"),
            ("ESHU_POSTGRES_DSN", dsn), ("ESHU_REDUCER_FAIRNESS_PROOF_DSN", dsn))


def _fanout_extra_envs(database: str) -> tuple[tuple[str, str], ...]:
    dsn = f"postgres://eshu:change-me@localhost:15432/{database}?sslmode=disable"
    return (("ESHU_REDUCER_FAIRNESS_PROOF_DSN", dsn),
            ("ESHU_CORRELATION_REOPEN_COST_PROOF_DSN", dsn))


QUEUE_GROUP_EXTRA_ENVS: dict[str, tuple[tuple[str, str], ...]] = {
    "claim_projector": _claim_extra_envs("eshu_claim_projector_scheduled"),
    "claim_reducer": (
        *_claim_extra_envs("eshu_claim_reducer_scheduled"),
        ("ESHU_REDUCER_ACK_RECLAIM_PROOF_DSN", "postgres://eshu:change-me@localhost:15432/postgres?sslmode=disable"),
        ("ESHU_REDUCER_ACK_RECLAIM_PROOF_DISPOSABLE", "'1'"),
    ),
    "fanout_reducer": _fanout_extra_envs("eshu_fanout_reducer_scheduled"),
    "fanout_ingestion": _fanout_extra_envs("eshu_fanout_ingestion_scheduled"),
    "fanout_clouddrift": _fanout_extra_envs("eshu_fanout_clouddrift_scheduled"),
    "readiness_a_queue": readiness_envs("eshu_readiness_a_queue_scheduled"),
    "readiness_b_queue": readiness_envs("eshu_readiness_b_queue_scheduled"),
    "readiness_a_generation": readiness_envs("eshu_readiness_a_generation_scheduled"),
    "readiness_b_generation": readiness_envs("eshu_readiness_b_generation_scheduled"),
    "readiness_b_facts_impact": readiness_envs("eshu_readiness_b_facts_impact_scheduled"),
    "readiness_b_supply_winners": (
        *readiness_envs("eshu_readiness_b_supply_winners_scheduled"),
        ("ESHU_POSTGRES_TEST_DSN", "postgres://eshu:change-me@localhost:15432/eshu_readiness_b_supply_winners_scheduled?sslmode=disable"),
        ("ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DSN", "postgres://eshu:change-me@localhost:15432/postgres?sslmode=disable"),
        ("ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DISPOSABLE", "'1'"),
    ),
    "readiness_a_ingestion": readiness_envs("eshu_readiness_a_ingestion_scheduled"),
    "readiness_b_ingestion": readiness_envs("eshu_readiness_b_ingestion_scheduled"),
    "readiness_a_ownedpackage": readiness_envs("eshu_readiness_a_ownedpackage_scheduled"),
    "readiness_a_relationship": readiness_envs("eshu_readiness_a_relationship_scheduled"),
    "readiness_a_cloudevidence": readiness_envs("eshu_readiness_a_cloudevidence_scheduled"),
    "readiness_b_clouddrift": readiness_envs("eshu_readiness_b_clouddrift_scheduled"),
    "readiness_b_freshness": readiness_envs("eshu_readiness_b_freshness_scheduled"),
    "readiness_b_liveness": (
        *readiness_envs("eshu_readiness_b_liveness_scheduled"),
        ("ESHU_GENERATION_LIVENESS_PROOF_DSN", "postgres://eshu:change-me@localhost:15432/eshu_readiness_b_liveness_scheduled?sslmode=disable"),
        ("ESHU_IDENTITY_EPOCH_LIVE", "'1'"),
    ),
    "ack_family_reducer": (("ESHU_POSTGRES_DSN", "postgres://eshu:change-me@localhost:15432/eshu_ack_reducer_scheduled?sslmode=disable"),),
    "ack_family_facts_store": (("ESHU_POSTGRES_DSN", "postgres://eshu:change-me@localhost:15432/eshu_ack_facts_store_scheduled?sslmode=disable"),),
    "readiness_facts_store": readiness_envs("eshu_readiness_facts_store_scheduled"),
}


GROUP_EXTRA_ENVS: dict[str, tuple[tuple[str, str], ...]] = {
    "aws_cloud": (("ESHU_AWS_CLOUD_STORE_PROOF_DISPOSABLE", "'1'"),),
    "clouddns": (("ESHU_CLOUD_DNS_STORE_PROOF_DISPOSABLE", "'1'"),),
    "cloudflare": (("ESHU_CLOUDFLARE_STORE_PROOF_DISPOSABLE", "'1'"),),
    "terraform_catalog": (("ESHU_TERRAFORM_CATALOG_PROOF_DISPOSABLE", "'1'"),),
    "ssmhost": (("ESHU_SSM_HOST_STORE_PROOF_DISPOSABLE", "'1'"),),
    "kubernetes_objects": (("ESHU_KUBERNETES_LIVE_OBJECTS_STORE_PROOF_DISPOSABLE", "'1'"),),
    "observability_assets": (("ESHU_OBSERVABILITY_ASSETS_STORE_PROOF_DISPOSABLE", "'1'"),),
    "pagerduty_entities": (("ESHU_PAGERDUTY_ENTITIES_STORE_PROOF_DISPOSABLE", "'1'"),),
    "cloud_posture": (("ESHU_CLOUD_POSTURE_STORE_PROOF_DISPOSABLE", "'1'"),),
    "supply_readmodel": (("ESHU_SUPPLY_CHAIN_READ_MODELS_STORE_PROOF_DISPOSABLE", "'1'"),), **READ_MODEL_PROOF_ENVS,
    "supply_evidence": (("ESHU_POSTGRES_DISPOSABLE", "'1'"),),
    "crossplane": (("ESHU_CROSSPLANE_REDRIVE_PROOF_DISPOSABLE", "'1'"),),
    "claim_intents": (
        ("ESHU_POSTGRES_TEST_DSN", "postgres://eshu:change-me@localhost:15432/eshu_claim_intents_scheduled?sslmode=disable"),
        ("ESHU_POSTGRES_DISPOSABLE", "'1'"),
    ),
    "claim": (
        ("ESHU_SHARED_PROJECTION_HEARTBEAT_PROOF_DSN", "postgres://eshu:change-me@localhost:15432/eshu_claim_scheduled?sslmode=disable"),  # #12593
        ("ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DISPOSABLE", "'1'"),
        ("ESHU_POSTGRES_DSN", "postgres://eshu:change-me@localhost:15432/eshu_claim_scheduled?sslmode=disable"),
        ("ESHU_REDUCER_FAIRNESS_PROOF_DSN", "postgres://eshu:change-me@localhost:15432/eshu_claim_scheduled?sslmode=disable"),
    ),
    "fanout": (("ESHU_REDUCER_FAIRNESS_PROOF_DSN", "postgres://eshu:change-me@localhost:15432/eshu_fanout_scheduled?sslmode=disable"),
               ("ESHU_CORRELATION_REOPEN_COST_PROOF_DSN", "postgres://eshu:change-me@localhost:15432/eshu_fanout_scheduled?sslmode=disable")),
    "search": (("ESHU_SEARCH_INDEX_PARTITION_LIVE", '"1"'),),
    "readiness_a": readiness_envs("eshu_readiness_a_scheduled"),
    "readiness_b": readiness_envs("eshu_readiness_b_scheduled"),
    # #12593: the halves' env shape plus the family local proof's own DSN.
    "readiness_c": (*readiness_envs("ifa_relationship_family_proof"),
                    ("ESHU_RELATIONSHIP_FAMILY_INDEX_PROOF_DSN", "postgres://eshu:change-me@localhost:15432/ifa_relationship_family_proof?sslmode=disable")),
    "ack_family": (("ESHU_POSTGRES_DSN", "postgres://eshu:change-me@localhost:15432/eshu_ack_scheduled?sslmode=disable"),), **QUEUE_GROUP_EXTRA_ENVS,
    "freshness_links_a": (("ESHU_7127_W11_COST", '"1"'),),
    "freshness_links_scale": (
        ("ESHU_7127_W11_COST", '"1"'),
        ("ESHU_RETENTION_TIMING_DSN", "postgres://eshu:change-me@localhost:15432/eshu_freshness_scheduled?sslmode=disable"),
        ("ESHU_RETENTION_TIMING_LABEL", '"freshness-links-scheduled"'),
        ("ESHU_RETENTION_TIMING_FIXTURES", '"link"'),
        ("ESHU_RETENTION_TIMING_FIXTURE", '"link"'),
        ("ESHU_RETENTION_TIMING_MODE", '"run"'),
        ("ESHU_CHANGED_SINCE_LINK_SCALE_DSN", "postgres://eshu:change-me@localhost:15432/eshu_freshness_scale?sslmode=disable"),
        ("ESHU_CHANGED_SINCE_LINK_SCALE_BASE_REF", '"HEAD"'),
        ("ESHU_CHANGED_SINCE_LINK_SCALE_ROUNDS", '"1"'),
        ("ESHU_CHANGED_SINCE_LINK_SCALE_VALID_ROUNDS", '"1"'),
        ("ESHU_CHANGED_SINCE_LINK_SCALE_DEADLINE", '"30m"'),
        ("ESHU_CHANGED_SINCE_LINK_SCALE_PROOF", '"p3"'),
    ),
}
