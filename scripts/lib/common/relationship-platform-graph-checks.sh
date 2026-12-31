#!/usr/bin/env bash
# shellcheck shell=bash
# shellcheck disable=SC2154 # GRAPH_QUERY_FILE and GRAPH_RELATIONSHIP_TYPES_FILE are set by the sourcing script.
# Graph-state assertions for scripts/verify/relationship-platform-compose.sh.
#
# Sourced, never executed. Defines verify_graph_state, which asserts the
# relationship-platform Neo4j projection (repository counts, typed
# relationship families, and the service-edge-api workload edges) using the
# eshu_neo4j_* helpers from compose_verification_assertions.sh and the
# caller's GRAPH_QUERY_FILE / GRAPH_RELATIONSHIP_TYPES_FILE paths. Split
# out to keep the compose verifier at or under the 500-line cap.
verify_graph_state() {
    eshu_neo4j_query_to_file "MATCH (n:Repository) RETURN count(n) AS count" "$GRAPH_QUERY_FILE"
    if ! tail -n 1 "$GRAPH_QUERY_FILE" | rg -q '^[1-9][0-9]*$'; then
        echo "Expected Repository nodes in Neo4j, got:" >&2
        cat "$GRAPH_QUERY_FILE" >&2
        return 1
    fi

    eshu_neo4j_query_to_file \
        "MATCH ()-[rel:DEPLOYS_FROM|DISCOVERS_CONFIG_IN|PROVISIONS_DEPENDENCY_FOR|RUNS_ON]->() RETURN DISTINCT type(rel) ORDER BY type(rel)" \
        "$GRAPH_RELATIONSHIP_TYPES_FILE"
    if ! rg -q 'DEPLOYS_FROM|DISCOVERS_CONFIG_IN|PROVISIONS_DEPENDENCY_FOR|RUNS_ON' "$GRAPH_RELATIONSHIP_TYPES_FILE"; then
        echo "Expected at least one typed relationship family in Neo4j, got:" >&2
        cat "$GRAPH_RELATIONSHIP_TYPES_FILE" >&2
        return 1
    fi

    eshu_neo4j_count_equals \
        "MATCH (:Repository {name:'service-edge-api'})-[:DEFINES]->(:Workload {id:'workload:service-edge-api'}) RETURN count(*)" \
        "1" \
        "service-edge-api should materialize exactly one workload node" \
        "$GRAPH_QUERY_FILE"
    eshu_neo4j_count_equals \
        "MATCH (:Workload {id:'workload:service-edge-api'})<-[:INSTANCE_OF]-(:WorkloadInstance {id:'workload-instance:service-edge-api:modern'}) RETURN count(*)" \
        "1" \
        "service-edge-api should materialize a modern workload instance" \
        "$GRAPH_QUERY_FILE"
    eshu_neo4j_count_equals \
        "MATCH (:WorkloadInstance {id:'workload-instance:service-edge-api:modern'})-[:DEPLOYMENT_SOURCE]->(:Repository {name:'deployment-kustomize'}) RETURN count(*)" \
        "1" \
        "service-edge-api modern instance should point at deployment-kustomize as a deployment source" \
        "$GRAPH_QUERY_FILE"
    eshu_neo4j_count_equals \
        "MATCH (:WorkloadInstance {id:'workload-instance:service-edge-api:modern'})-[:RUNS_ON]->(:Platform {kind:'kubernetes', name:'modern'}) RETURN count(*)" \
        "1" \
        "service-edge-api modern instance should run on the modern kubernetes platform" \
        "$GRAPH_QUERY_FILE"
    eshu_neo4j_count_equals \
        "MATCH (:Workload {id:'workload:service-edge-api'})-[:DEPENDS_ON]->(:Workload {id:'workload:service-worker-jobs'}) RETURN count(*)" \
        "1" \
        "service-edge-api workload should depend on service-worker-jobs" \
        "$GRAPH_QUERY_FILE"
    eshu_neo4j_count_equals \
        "MATCH (:Repository {name:'deployment-helm'})-[:DEPLOYS_FROM]->(:Repository {name:'service-edge-api'}) RETURN count(*)" \
        "1" \
        "deployment-helm repository should have a DEPLOYS_FROM edge to service-edge-api" \
        "$GRAPH_QUERY_FILE"
    eshu_neo4j_count_equals \
        "MATCH (:Repository {name:'deployment-kustomize'})-[:DEPLOYS_FROM]->(:Repository {name:'service-edge-api'}) RETURN count(*)" \
        "1" \
        "deployment-kustomize repository should have a DEPLOYS_FROM edge to service-edge-api" \
        "$GRAPH_QUERY_FILE"
    eshu_neo4j_count_equals \
        "MATCH (:Repository {name:'delivery-argocd'})-[:DEPLOYS_FROM]->(:Repository {name:'deployment-kustomize'}) RETURN count(*)" \
        "1" \
        "delivery-argocd repository should have a DEPLOYS_FROM edge to deployment-kustomize (ApplicationSet template source equals its generator config repository)" \
        "$GRAPH_QUERY_FILE"
    eshu_neo4j_count_equals \
        "MATCH (:Repository {name:'service-edge-api'})-[:DEPLOYS_FROM]->(:Repository {name:'delivery-legacy-automation'}) RETURN count(*)" \
        "1" \
        "service-edge-api repository should retain reusable-workflow DEPLOYS_FROM evidence to delivery-legacy-automation" \
        "$GRAPH_QUERY_FILE"
}
