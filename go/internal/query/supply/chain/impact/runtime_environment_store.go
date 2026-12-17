// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"fmt"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

// The candidate CTE is deliberately materialized and the aggregate remains
// correlated inside LATERAL. PostgreSQL otherwise flattens the 200 candidates
// behind the environment index, multiplying a hot fact set by every candidate.
// The measured shape performs one artifact-digest index search per candidate.
//
// The fact probe below is fenced with OFFSET 0 (#7552). Without the fence the
// planner multiplies the transitively implied scope join clauses (rows=1
// estimated for 901 actual active pairs), plans scope-first, and probes per
// candidate once per active pair (180,200 probes at 901 pairs). The fence keeps
// the artifact-index probe on the outer side of the lateral nest loop; the
// scope tables are then reached by indexed lookup from each matched fact row.
// Row-set equivalence with the unfenced shape is pinned by
// TestRuntimeEnvironmentEvidenceManyPairsStayFactFirstLive and the
// #7552 evidence note.
const selectSupplyChainImpactRuntimeEnvironmentEvidenceQueryTemplate = `
WITH candidate_pairs AS MATERIALIZED (
  SELECT DISTINCT BTRIM(candidate.digest) AS digest,
                  BTRIM(candidate.environment) AS environment
  FROM UNNEST($1::text[], $2::text[]) AS candidate(digest, environment)
  WHERE BTRIM(candidate.digest) <> ''
    AND BTRIM(candidate.environment) <> ''
)
SELECT candidate.digest,
       candidate.environment,
       confirmation.environment_evidence
FROM candidate_pairs AS candidate
CROSS JOIN LATERAL (
  SELECT CASE
           WHEN BOOL_OR(BTRIM(COALESCE(fact.payload->>'environment_evidence', '')) = 'deploy_event')
             THEN 'deploy_event'
           ELSE 'declared'
         END AS environment_evidence
  FROM (
    SELECT fact.*
    FROM fact_records AS fact
    WHERE fact.fact_kind = 'reducer_ci_cd_run_correlation'
      AND fact.is_tombstone = FALSE
      AND fact.payload->>'artifact_digest' = candidate.digest
      AND BTRIM(COALESCE(fact.payload->>'environment', '')) = candidate.environment
      AND BTRIM(COALESCE(fact.payload->>'outcome', '')) IN ('', 'exact', 'derived')
      AND LOWER(BTRIM(COALESCE(fact.payload->>'provenance_only', ''))) <> 'true'
    OFFSET 0
  ) AS fact
  JOIN ingestion_scopes AS scope
    ON scope.scope_id = fact.scope_id
   AND scope.active_generation_id = fact.generation_id
  JOIN scope_generations AS generation
    ON generation.scope_id = fact.scope_id
   AND generation.generation_id = fact.generation_id
%s
  WHERE generation.status = 'active'
    AND (
          (
            COALESCE(cardinality($3::text[]), 0) = 0
            AND COALESCE(cardinality($4::text[]), 0) = 0
          )
          OR runtime_repository.repository_id = ANY($3::text[])
          OR fact.scope_id = ANY($4::text[])
        )
  HAVING COUNT(*) > 0
) AS confirmation
ORDER BY candidate.digest, candidate.environment`

var selectSupplyChainImpactRuntimeEnvironmentEvidenceQuery = fmt.Sprintf(
	selectSupplyChainImpactRuntimeEnvironmentEvidenceQueryTemplate,
	supplyChainRuntimeRepositoryDecoderJoin(
		"fact.payload",
		"fact.scope_id",
		"runtime_repository",
	),
)

// ListSupplyChainImpactRuntimeEnvironmentEvidence confirms finding-bound
// digest/environment candidates against current, active, authorized, accepted
// CI/CD correlation facts. Candidate names select the read only; baked evidence
// values are never trusted. The grouped result contains at most one row per
// input pair and deploy_event wins over declared across matching facts.
func (s PostgresFindingStore) ListSupplyChainImpactRuntimeEnvironmentEvidence(
	ctx context.Context,
	candidates []RuntimeEnvironmentCandidate,
	allowedRepositoryIDs []string,
	allowedScopeIDs []string,
) (map[string]map[string]string, error) {
	out := make(map[string]map[string]string)
	if len(candidates) == 0 {
		return out, nil
	}
	if len(candidates) > maxSupplyChainRuntimeEnvironmentCandidates {
		return nil, fmt.Errorf(
			"supply chain runtime environment candidates exceed limit %d",
			maxSupplyChainRuntimeEnvironmentCandidates,
		)
	}
	if s.DB == nil && s.reader == nil {
		return nil, fmt.Errorf("supply chain runtime environment evidence database is required")
	}
	digests := make([]string, 0, len(candidates))
	environments := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		digest := strings.TrimSpace(candidate.SubjectDigest)
		environment := strings.TrimSpace(candidate.Environment)
		if digest == "" || environment == "" {
			continue
		}
		digests = append(digests, digest)
		environments = append(environments, environment)
	}
	if len(digests) == 0 {
		return out, nil
	}
	rows, err := s.queryer().QueryContext(
		ctx,
		selectSupplyChainImpactRuntimeEnvironmentEvidenceQuery,
		array.Of(digests),
		array.Of(environments),
		array.Of(allowedRepositoryIDs),
		array.Of(allowedScopeIDs),
	)
	if err != nil {
		return nil, fmt.Errorf("list supply chain impact runtime environment evidence: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var digest, environment, evidence string
		if err := rows.Scan(&digest, &environment, &evidence); err != nil {
			return nil, fmt.Errorf("scan supply chain impact runtime environment evidence: %w", err)
		}
		digest = strings.TrimSpace(digest)
		environment = strings.TrimSpace(environment)
		if digest == "" || environment == "" {
			continue
		}
		out[digest] = RecordRuntimeEnvironmentEvidence(
			out[digest],
			environment,
			evidence,
		)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read supply chain impact runtime environment evidence: %w", err)
	}
	return out, nil
}

// SelectKubernetesNamespaceEnvironmentsByDigestQuery resolves digest-scoped
// live KubernetesNamespace (#5434/#12160) canonical environments for a bounded
// page of distinct subject digests. The correlation probe is fenced with
// OFFSET 0 inside LATERAL so PostgreSQL always probes
// fact_records_kubernetes_correlation_image_lookup_idx by source_digest first,
// latest_namespace_envs drives from the page's distinct matched
// (cluster_id, namespace) pairs (digest_namespace_pairs) via a LATERAL probe
// fenced with OFFSET 0 over migration 428's
// fact_records_kubernetes_live_namespace_lookup_idx in (observed_at DESC,
// fact_id DESC) order with LIMIT 1 after active-generation checks — so pages
// with zero correlations execute zero namespace probes and a 2-digest page
// probes only its matched (cluster_id, namespace) pairs instead of scanning
// and ranking every active namespace in the fleet. The outer
// (cluster_id, namespace) match runs through UNION ALL + GROUP BY so
// PostgreSQL never chooses an O(N*M) Nested Loop when both CTEs estimate rows=1.
// Under a scoped grant ($2/$3), both the correlation scope and the namespace
// scope must be granted.
var SelectKubernetesNamespaceEnvironmentsByDigestQuery = `
WITH candidate_digests AS MATERIALIZED (
  SELECT DISTINCT BTRIM(candidate.digest) AS subject_digest
  FROM UNNEST($1::text[]) AS candidate(digest)
  WHERE BTRIM(candidate.digest) <> ''
),
digest_correlations AS MATERIALIZED (
  SELECT candidate.subject_digest,
         BTRIM(corr.payload->>'cluster_id') AS cluster_id,
         BTRIM(corr.payload->>'namespace') AS namespace
  FROM candidate_digests AS candidate
  CROSS JOIN LATERAL (
    SELECT corr_fact.scope_id,
           corr_fact.generation_id,
           corr_fact.payload
    FROM fact_records AS corr_fact
    WHERE corr_fact.payload->>'source_digest' = candidate.subject_digest` +
	supplyChainKubernetesCorrelationExactDigestPredicatesSQL("corr_fact") + `
    OFFSET 0
  ) AS corr
  JOIN ingestion_scopes AS corr_scope
    ON corr_scope.scope_id = corr.scope_id
   AND corr_scope.active_generation_id = corr.generation_id
  JOIN scope_generations AS corr_generation
    ON corr_generation.scope_id = corr.scope_id
   AND corr_generation.generation_id = corr.generation_id
  WHERE corr_generation.status = 'active'
    AND (
          (
            COALESCE(cardinality($2::text[]), 0) = 0
            AND COALESCE(cardinality($3::text[]), 0) = 0
          )
          OR corr.scope_id = ANY($3::text[])
        )
),
digest_namespace_pairs AS MATERIALIZED (
  SELECT DISTINCT cluster_id,
                  namespace
  FROM digest_correlations
),
latest_namespace_envs AS MATERIALIZED (
  SELECT pair.cluster_id,
         pair.namespace,
         latest_ns.ns_scope_id,
         latest_ns.canonical_env
  FROM digest_namespace_pairs AS pair
  CROSS JOIN LATERAL (
    SELECT ns_fact.scope_id AS ns_scope_id,
           ` + supplyChainKubernetesNamespaceCanonicalEnvSQL("ns_fact") + ` AS canonical_env
    FROM (
      SELECT fact.scope_id,
             fact.generation_id,
             fact.observed_at,
             fact.fact_id,
             fact.payload
      FROM fact_records AS fact
      WHERE fact.domain_family = 'kubernetes_runtime'
        AND fact.fact_kind = '` + kubernetesNamespaceFactKindQuery + `'
        AND fact.is_tombstone = FALSE
        AND jsonb_typeof(fact.payload->'cluster_id') = 'string'
        AND BTRIM(fact.payload->>'cluster_id') = pair.cluster_id
        AND jsonb_typeof(fact.payload->'namespace') = 'string'
        AND BTRIM(fact.payload->>'namespace') = pair.namespace
      ORDER BY fact.observed_at DESC, fact.fact_id DESC
      OFFSET 0
    ) AS ns_fact
    JOIN ingestion_scopes AS ns_scope
      ON ns_scope.scope_id = ns_fact.scope_id
     AND ns_scope.active_generation_id = ns_fact.generation_id
    JOIN scope_generations AS ns_generation
      ON ns_generation.scope_id = ns_fact.scope_id
     AND ns_generation.generation_id = ns_fact.generation_id
    WHERE ns_scope.scope_kind = 'cluster'
      AND ns_scope.active_generation_id IS NOT NULL
      AND ns_generation.status = 'active'
    ORDER BY ns_fact.observed_at DESC, ns_fact.fact_id DESC
    LIMIT 1
  ) AS latest_ns
)
SELECT DISTINCT matched_digest.subject_digest,
                matched_ns.canonical_env
FROM (
  SELECT matched.cluster_id,
         matched.namespace,
         MAX(matched.canonical_env) AS canonical_env,
         ARRAY_AGG(matched.subject_digest) FILTER (WHERE matched.subject_digest IS NOT NULL) AS subject_digests
  FROM (
    SELECT ns.cluster_id,
           ns.namespace,
           ns.canonical_env,
           NULL::text AS subject_digest
    FROM latest_namespace_envs AS ns
    WHERE ns.canonical_env <> ''
      AND (
            (
              COALESCE(cardinality($2::text[]), 0) = 0
              AND COALESCE(cardinality($3::text[]), 0) = 0
            )
            OR ns.ns_scope_id = ANY($3::text[])
          )

    UNION ALL

    SELECT corr.cluster_id,
           corr.namespace,
           NULL::text AS canonical_env,
           corr.subject_digest
    FROM digest_correlations AS corr
  ) AS matched
  GROUP BY matched.cluster_id, matched.namespace
  HAVING MAX(matched.canonical_env) IS NOT NULL
     AND COUNT(matched.subject_digest) > 0
) AS matched_ns
CROSS JOIN LATERAL UNNEST(matched_ns.subject_digests) AS matched_digest(subject_digest)
ORDER BY matched_digest.subject_digest, matched_ns.canonical_env`

// ListSupplyChainImpactKubernetesNamespaceEnvironments resolves digest-keyed
// canonical #5434 KubernetesNamespace environments for the distinct non-empty
// subject digests on a findings/explain page (#12160). Results stay strictly
// keyed by subject digest — never folded into repository runtime context and
// never fabricating #5426 EnvironmentEvidence.
func (s PostgresFindingStore) ListSupplyChainImpactKubernetesNamespaceEnvironments(
	ctx context.Context,
	subjectDigests []string,
	allowedRepositoryIDs []string,
	allowedScopeIDs []string,
) (map[string][]string, error) {
	out := make(map[string][]string)
	if len(subjectDigests) == 0 {
		return out, nil
	}
	seen := make(map[string]struct{}, len(subjectDigests))
	digests := make([]string, 0, len(subjectDigests))
	for _, raw := range subjectDigests {
		digest := strings.TrimSpace(raw)
		if digest == "" {
			continue
		}
		if _, dup := seen[digest]; dup {
			continue
		}
		seen[digest] = struct{}{}
		digests = append(digests, digest)
	}
	if len(digests) == 0 {
		return out, nil
	}
	if len(digests) > supplyChainImpactFindingMaxLimit {
		return nil, fmt.Errorf(
			"supply chain kubernetes namespace environment digests exceed limit %d",
			supplyChainImpactFindingMaxLimit,
		)
	}
	if s.DB == nil && s.reader == nil {
		return nil, fmt.Errorf("supply chain impact kubernetes namespace environment database is required")
	}
	rows, err := s.queryer().QueryContext(
		ctx,
		SelectKubernetesNamespaceEnvironmentsByDigestQuery,
		array.Of(digests),
		array.Of(allowedRepositoryIDs),
		array.Of(allowedScopeIDs),
	)
	if err != nil {
		return nil, fmt.Errorf("list supply chain impact kubernetes namespace environments: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var rowCount int
	for rows.Next() {
		var digest, canonicalEnv string
		if err := rows.Scan(&digest, &canonicalEnv); err != nil {
			return nil, fmt.Errorf("scan supply chain impact kubernetes namespace environment: %w", err)
		}
		digest = strings.TrimSpace(digest)
		canonicalEnv = strings.TrimSpace(canonicalEnv)
		if digest == "" || canonicalEnv == "" {
			continue
		}
		out[digest] = append(out[digest], canonicalEnv)
		rowCount++
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read supply chain impact kubernetes namespace environments: %w", err)
	}
	trace.SpanFromContext(ctx).SetAttributes(
		attribute.Int("eshu.query.runtime_context_rows_kubernetes_namespace_env", rowCount),
	)
	return out, nil
}
