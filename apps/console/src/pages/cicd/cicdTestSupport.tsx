import { useLocation } from "react-router";

export function LocationProbe(): React.JSX.Element {
  const location = useLocation();
  return <output data-testid="ci-cd-location">{location.pathname + location.search}</output>;
}

export function truthEnvelope(capability: string) {
  return {
    basis: "semantic_facts",
    capability,
    freshness: { state: "fresh" },
    level: "derived",
    profile: "local_authoritative",
  };
}

export function countPayload(): Record<string, unknown> {
  return {
    by_environment: { prod: 30, stage: 12 },
    by_outcome: { derived: 10, exact: 32 },
    by_provider: { github_actions: 42 },
    scope: { environment: "prod", repository_id: "repo-api" },
    total_correlations: 42,
  };
}

export function inventoryPayload(): Record<string, unknown> {
  return {
    buckets: [
      { count: 32, dimension: "outcome", value: "exact" },
      { count: 10, dimension: "outcome", value: "derived" },
    ],
    count: 2,
    group_by: "outcome",
    limit: 25,
    next_offset: null,
    offset: 0,
    scope: { environment: "prod", repository_id: "repo-api" },
    truncated: false,
  };
}

export function listPayload() {
  return {
    collector_readiness: {
      collector_kind: "ci_cd_run",
      counts: { results_returned: 1, results_truncated: false },
      readiness_state: "ready_with_results",
    },
    correlations: [
      {
        artifact_digest: "sha256:abc",
        canonical_target: "checkout-api",
        canonical_writes: 1,
        commit_sha: "abc123",
        correlation_id: "correlation-1",
        correlation_kind: "workflow_artifact",
        environment: "prod",
        environment_evidence: "deploy_event",
        evidence_fact_ids: ["fact-run", "fact-artifact"],
        image_ref: "registry.example.test/team/api:prod",
        outcome: "exact",
        provider: "github_actions",
        provenance_only: false,
        reason: "workflow artifact digest matched image identity",
        repository_id: "repo-api",
        run_id: "12345",
      },
    ],
    count: 1,
    evidence_summary: {
      live_run_correlations: { count: 1, state: "present", truncated: false },
      missing_evidence: ["ci_run_to_image_artifact_evidence_missing"],
      run_artifact_evidence: {
        ambiguous_count: 0,
        artifact_digest_count: 1,
        count: 1,
        image_ref_count: 1,
        state: "present",
      },
      static_workflow_artifacts: {
        candidate_pool_status: "unknown_at_limit",
        count: 2,
        evidence_class: "workflow_image_ref",
        image_ref_count: 1,
        paths: [".github/workflows/deploy.yml"],
        state: "present",
        truncated: false,
      },
    },
    limit: 25,
    truncated: false,
  };
}
