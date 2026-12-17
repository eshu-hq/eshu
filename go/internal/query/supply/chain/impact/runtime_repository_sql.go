// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import "fmt"

// supplyChainRuntimeRepositoryDecoderJoin renders the canonical SQL decoder
// for a runtime fact's repository anchor. Its precedence must match
// supplyChainRuntimeContextRepositoryID: direct payload repository, payload
// scope or (only when payload scope is blank) envelope scope, then the first
// repository-like related scope, then the raw selected scope.
//
// Expressions and aliases are internal SQL identifiers selected by callers,
// never request values. Keeping this decoder shared makes filter membership
// and response hydration authorize and fold the same canonical repository.
func supplyChainRuntimeRepositoryDecoderJoin(
	payloadExpr string,
	scopeExpr string,
	alias string,
) string {
	return fmt.Sprintf(`
LEFT JOIN LATERAL (
  SELECT COALESCE(
           NULLIF(BTRIM(
             CASE
               WHEN jsonb_typeof(%[1]s->'repository_id') = 'string'
                 THEN %[1]s->>'repository_id'
             END
           ), ''),
           NULLIF(BTRIM(
             CASE
               WHEN jsonb_typeof(%[1]s->'repo_id') = 'string'
                 THEN %[1]s->>'repo_id'
             END
           ), ''),
           CASE
             WHEN selected_scope.value LIKE 'repository:%%'
               THEN selected_scope.value
             WHEN selected_scope.value LIKE 'git-repository-scope:%%'
               THEN NULLIF(BTRIM(SUBSTRING(selected_scope.value FROM 22)), '')
           END,
           (
             SELECT decoded_related.repository_id
             FROM (
               SELECT related.ordinal,
                      CASE
                        WHEN BTRIM(related.value) LIKE 'repository:%%'
                          THEN BTRIM(related.value)
                        WHEN BTRIM(related.value) LIKE 'git-repository-scope:%%'
                          THEN NULLIF(BTRIM(SUBSTRING(related.value FROM 22)), '')
                      END AS repository_id
               FROM jsonb_array_elements_text(
                 CASE
                   WHEN jsonb_typeof(%[1]s->'related_scope_ids') = 'array'
                     THEN %[1]s->'related_scope_ids'
                   WHEN jsonb_typeof(%[1]s->'related_scope_ids') = 'string'
                     THEN jsonb_build_array(%[1]s->'related_scope_ids')
                   ELSE '[]'::jsonb
                 END
               ) WITH ORDINALITY AS related(value, ordinal)
             ) AS decoded_related
             WHERE COALESCE(decoded_related.repository_id, '') <> ''
             ORDER BY decoded_related.ordinal
             LIMIT 1
           ),
           selected_scope.value
         ) AS repository_id
  FROM (
    SELECT COALESCE(
             NULLIF(BTRIM(
               CASE
                 WHEN jsonb_typeof(%[1]s->'scope_id') = 'string'
                   THEN %[1]s->>'scope_id'
               END
             ), ''),
             NULLIF(BTRIM(%[2]s), '')
           ) AS value
  ) AS selected_scope
) AS %[3]s ON TRUE`,
		payloadExpr,
		scopeExpr,
		alias,
	)
}

const (
	// kubernetesNamespaceFactKindQuery and kubernetesCorrelationFactKindQuery
	// are the closed fact kinds joined for #12160 digest-scoped live
	// KubernetesNamespace (#5434) environment attribution.
	kubernetesNamespaceFactKindQuery   = "kubernetes_live.namespace"
	kubernetesCorrelationFactKindQuery = "reducer_kubernetes_correlation"

	// supplyChainKubernetesKnownEnvNamesSQL is the exact 12-value union from
	// environment.IsKnownToken (go/internal/environment/environment.go).
	supplyChainKubernetesKnownEnvNamesSQL = `'prod', 'production', 'qa', 'stage', 'staging', 'uat', 'preprod', 'dev', 'development', 'test', 'sandbox', 'preview'`

	// supplyChainKubernetesCanonicalEnvsSQL is the closed 9-token canonical
	// output vocabulary of environment.Canonical over environment.IsKnownToken.
	supplyChainKubernetesCanonicalEnvsSQL = `'prod', 'qa', 'stage', 'uat', 'preprod', 'dev', 'test', 'sandbox', 'preview'`
)

// supplyChainKubernetesNamespaceCanonicalEnvSQL renders the #5434 namespace
// label environment decoder on fact alias factAlias: checks the plain
// "environment" label first, then falls through to
// "app.kubernetes.io/environment" only when the first key is absent, non-string,
// or not in the 12-token environment.IsKnownToken set, mapping aliases through
// environment.Canonical (production->prod, staging->stage, development->dev)
// and returning ” for unbound or unknown labels.
func supplyChainKubernetesNamespaceCanonicalEnvSQL(factAlias string) string {
	return supplyChainKubernetesNamespaceLabelsCanonicalEnvSQL(factAlias + `.payload->'labels'`)
}

// supplyChainKubernetesNamespaceLabelsCanonicalEnvSQL is the #5434 decoder
// over one labels JSONB expression, shared by the fact payload form above
// and the kubernetes_live_objects_current.labels column form below so both
// sources decode with identical precedence, token gate, and alias mapping.
func supplyChainKubernetesNamespaceLabelsCanonicalEnvSQL(labelsExpr string) string {
	keyExpr := func(key string) string {
		raw := labelsExpr + `->>'` + key + `'`
		norm := `LOWER(BTRIM(` + raw + `))`
		return `WHEN jsonb_typeof(` + labelsExpr + `) = 'object'
       AND jsonb_typeof(` + labelsExpr + `->'` + key + `') = 'string'
       AND ` + norm + ` IN (` + supplyChainKubernetesKnownEnvNamesSQL + `)
        THEN CASE ` + norm + `
               WHEN 'production' THEN 'prod'
               WHEN 'staging' THEN 'stage'
               WHEN 'development' THEN 'dev'
               ELSE ` + norm + `
             END`
	}
	return `CASE
      ` + keyExpr("environment") + `
      ` + keyExpr("app.kubernetes.io/environment") + `
      ELSE ''
    END`
}

// supplyChainKubernetesNamespaceLatestActiveSQL selects the current
// namespace environment binding per (cluster_id, namespace) from the
// kubernetes_live_objects_current read model (#12920 PR1), which the
// kubernetes_namespace_materialization domain maintains from
// kubernetes_live.namespace facts. A Namespace row is cluster-scoped, so
// its name column is the namespace and its namespace column stays ”.
// Only columns in the standard read-model grant set are referenced.
//
// The table is keyed by (cluster_id, object_id), and object_id carries
// the object UID, so a recreated namespace or a second scope observing
// the same cluster can leave two rows for one (cluster_id, name); the
// ROW_NUMBER rank on (observed_at DESC, object_id DESC) keeps the newest
// one, mirroring the legacy fact rank on (observed_at DESC, fact_id DESC).
// Rows are written only for the scope's active generation (a superseded
// generation's write is skipped whole under the cluster lock), tombstones
// delete rows, and scope retirement deletes the scope row, which cascades
// to its read-model rows. The ingestion_scopes/scope_generations joins
// additionally exclude rows whose cluster scope is soft-retired (no active
// generation, or its active generation is not 'active') during the window
// before that cascade runs, without referencing ns_obj.generation_id,
// which is outside the read-model grant set. The v1 api_version and
// blank-namespace predicates keep cluster-scoped core Namespace rows
// (buildNamespace writes gvr 'core/v1/namespaces' and a blank namespace)
// distinct from any CRD row that merely reuses kind='Namespace'.
// The canonical_env <> ” check MUST stay in callers, outside this rank,
// so a newer unbound namespace snapshot (labels '{}' after the projector
// upserts an unlabeled fact) supersedes an older labeled snapshot
// instead of resurrecting a stale environment.
func supplyChainKubernetesNamespaceLatestActiveSQL(extraWhere string) string {
	return `
    SELECT ns_ranked.cluster_id,
           ns_ranked.namespace,
           ns_ranked.ns_scope_id,
           ns_ranked.canonical_env
    FROM (
      SELECT ns_obj.cluster_id,
             ns_obj.name AS namespace,
             ns_obj.scope_id AS ns_scope_id,
             ` + supplyChainKubernetesNamespaceLabelsCanonicalEnvSQL("ns_obj.labels") + ` AS canonical_env,
             ROW_NUMBER() OVER (
               PARTITION BY ns_obj.cluster_id,
                            ns_obj.name
               ORDER BY ns_obj.observed_at DESC,
                        ns_obj.object_id DESC
             ) AS ns_rank
      FROM kubernetes_live_objects_current AS ns_obj
      JOIN ingestion_scopes AS ns_scope
        ON ns_scope.scope_id = ns_obj.scope_id
       AND ns_scope.scope_kind = 'cluster'
       AND ns_scope.active_generation_id IS NOT NULL
      JOIN scope_generations AS ns_generation
        ON ns_generation.scope_id = ns_obj.scope_id
       AND ns_generation.generation_id = ns_scope.active_generation_id
      WHERE ns_generation.status = 'active'
        AND ns_obj.kind = 'Namespace'
        AND ns_obj.api_version = 'v1'
        AND ns_obj.namespace = ''
        AND ns_obj.cluster_id <> ''
        AND ns_obj.name <> ''` + extraWhere + `
    ) AS ns_ranked
    WHERE ns_ranked.ns_rank = 1`
}

// supplyChainKubernetesCorrelationExactDigestPredicatesSQL renders the strict
// #12160 admission predicates on a reducer_kubernetes_correlation fact alias:
// exact outcome, digest join_mode, empty identity_edge_key, not provenance_only,
// and non-empty string source_digest, cluster_id, and namespace.
func supplyChainKubernetesCorrelationExactDigestPredicatesSQL(corrAlias string) string {
	return `
      AND ` + corrAlias + `.fact_kind = '` + kubernetesCorrelationFactKindQuery + `'
      AND ` + corrAlias + `.domain_family = 'reducer_derived'
      AND ` + corrAlias + `.is_tombstone = FALSE
      AND jsonb_typeof(` + corrAlias + `.payload->'outcome') = 'string'
      AND ` + corrAlias + `.payload->>'outcome' = 'exact'
      AND jsonb_typeof(` + corrAlias + `.payload->'join_mode') = 'string'
      AND BTRIM(` + corrAlias + `.payload->>'join_mode') = 'digest'
      AND BTRIM(COALESCE(` + corrAlias + `.payload->>'identity_edge_key', '')) = ''
      AND LOWER(BTRIM(COALESCE(` + corrAlias + `.payload->>'provenance_only', ''))) <> 'true'
      AND jsonb_typeof(` + corrAlias + `.payload->'source_digest') = 'string'
      AND BTRIM(` + corrAlias + `.payload->>'source_digest') <> ''
      AND jsonb_typeof(` + corrAlias + `.payload->'cluster_id') = 'string'
      AND BTRIM(` + corrAlias + `.payload->>'cluster_id') <> ''
      AND jsonb_typeof(` + corrAlias + `.payload->'namespace') = 'string'
      AND BTRIM(` + corrAlias + `.payload->>'namespace') <> ''`
}

// supplyChainKubernetesCorrelationActiveDigestSubquerySQL anchors active exact
// digest-mode reducer_kubernetes_correlation facts on active cluster scopes
// (DomainKubernetesCorrelation writes strictly into cluster scopes) so PostgreSQL
// probes fact_records_scope_generation_idx for active cluster generations only
// instead of scanning fact_records_kubernetes_correlation_image_lookup_idx
// across historical superseded generations.
func supplyChainKubernetesCorrelationActiveDigestSubquerySQL(extraWhere string) string {
	return `
    SELECT BTRIM(corr_fact.payload->>'cluster_id') AS cluster_id,
           BTRIM(corr_fact.payload->>'namespace') AS namespace,
           BTRIM(corr_fact.payload->>'source_digest') AS source_digest,
           corr_fact.scope_id AS corr_scope_id
    FROM ingestion_scopes AS corr_scope
    JOIN scope_generations AS corr_generation
      ON corr_generation.scope_id = corr_scope.scope_id
     AND corr_generation.generation_id = corr_scope.active_generation_id
    JOIN fact_records AS corr_fact
      ON corr_fact.scope_id = corr_scope.scope_id
     AND corr_fact.generation_id = corr_scope.active_generation_id
    WHERE corr_scope.scope_kind = 'cluster'
      AND corr_scope.active_generation_id IS NOT NULL
      AND corr_generation.status = 'active'` +
		supplyChainKubernetesCorrelationExactDigestPredicatesSQL("corr_fact") +
		extraWhere
}

// supplyChainKubernetesFilterEnvironmentMatchesCTESQL renders the
// runtime_kubernetes_environment_matches CTE body for runtime_filter_sql.go
// using %[3]s (environment), %[4]s (allowed repos), and %[5]s (allowed scopes)
// format verbs so runtime_filter_sql.go stays under the 500-line file cap.
// Joining ns_env and corr_active via UNION ALL + GROUP BY (cluster_id,
// namespace) forces a Hash/GroupAggregate match instead of an O(N*M) Nested Loop
// when both CTEs estimate rows=1 under custom or generic plans.
var supplyChainKubernetesFilterEnvironmentMatchesCTESQL = `
runtime_kubernetes_environment_matches AS MATERIALIZED (
  WITH ns_env AS MATERIALIZED (` + supplyChainKubernetesNamespaceLatestActiveSQL(`
      AND %[3]s <> ''
      AND BTRIM(%[3]s) IN (`+supplyChainKubernetesCanonicalEnvsSQL+`)
      AND (
            (
              COALESCE(cardinality(%[4]s::text[]), 0) = 0
              AND COALESCE(cardinality(%[5]s::text[]), 0) = 0
            )
            OR ns_obj.scope_id = ANY(%[5]s::text[])
          )`) + `
  ),
  corr_active AS MATERIALIZED (` + supplyChainKubernetesCorrelationActiveDigestSubquerySQL(`
      AND %[3]s <> ''
      AND BTRIM(%[3]s) IN (`+supplyChainKubernetesCanonicalEnvsSQL+`)
      AND (
            (
              COALESCE(cardinality(%[4]s::text[]), 0) = 0
              AND COALESCE(cardinality(%[5]s::text[]), 0) = 0
            )
            OR corr_scope.scope_id = ANY(%[5]s::text[])
          )`) + `
  ),
  matched_ns_corr AS (
    SELECT matched.cluster_id,
           matched.namespace,
           ARRAY_AGG(matched.source_digest) FILTER (WHERE matched.source_digest IS NOT NULL) AS source_digests
    FROM (
      SELECT ns_env.cluster_id,
             ns_env.namespace,
             1 AS has_ns,
             NULL::text AS source_digest
      FROM ns_env
      WHERE ns_env.canonical_env = BTRIM(%[3]s)

      UNION ALL

      SELECT corr_active.cluster_id,
             corr_active.namespace,
             0 AS has_ns,
             corr_active.source_digest
      FROM corr_active
    ) AS matched
    GROUP BY matched.cluster_id, matched.namespace
    HAVING MAX(matched.has_ns) = 1
       AND COUNT(matched.source_digest) > 0
  )
  SELECT DISTINCT digest.subject_digest
  FROM matched_ns_corr
  CROSS JOIN LATERAL UNNEST(matched_ns_corr.source_digests) AS digest(subject_digest)
  WHERE %[3]s <> ''
    AND BTRIM(%[3]s) IN (` + supplyChainKubernetesCanonicalEnvsSQL + `)
),`
