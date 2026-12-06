// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/scope"
)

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

// selectSupplyChainImpactRuntimeContextArmTemplate renders one arm of the
// runtime-context UNION (#11447 Plan C): the byte-identical
// active-generation joins, repository-decoder lateral, grant predicate, and
// final decoded-membership predicate, parameterized only by the per-arm kind
// predicate and the arm prefilter (the three %s verbs in order). Arms are
// superset prefilters only — the decoder and the final predicate do the
// exact filtering, never arm-specific semantics. Parameter ordinals are
// stable across arms so one bind list serves the whole UNION: $1 candidates,
// $2/$3 scoped grants, $4 the candidate scope closure (each candidate plus
// its git-repository-scope envelope form, derived by
// supplyChainRuntimeContextClosureScopes).
const selectSupplyChainImpactRuntimeContextArmTemplate = `
SELECT fact.fact_kind,
       fact.scope_id,
       fact.payload,
       runtime_repository.repository_id
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
%s
WHERE %s
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND (%s)
  AND (
        (
          COALESCE(cardinality($2::text[]), 0) = 0
          AND COALESCE(cardinality($3::text[]), 0) = 0
        )
        OR runtime_repository.repository_id = ANY($2::text[])
        OR fact.scope_id = ANY($3::text[])
      )
  AND runtime_repository.repository_id = ANY($1::text[])`

// supplyChainRuntimeContextKindList renders the closed kind set as inline
// literals from the single source RuntimeContextFactKinds. Literals (not a
// kinds parameter) let the planner prove kind-partial index predicates at
// plan time.
func supplyChainRuntimeContextKindList() string {
	quoted := make([]string, 0, len(RuntimeContextFactKinds))
	for _, kind := range RuntimeContextFactKinds {
		quoted = append(quoted, "'"+kind+"'")
	}
	return "fact.fact_kind IN (" + strings.Join(quoted, ", ") + ")"
}

// supplyChainRuntimeContextClosureScopes derives the scope closure for a
// candidate set: each candidate plus its git-repository-scope envelope form.
// The closure arm probes this set; the per-kind outside arms exclude it, so
// the arms are disjoint by construction and UNION ALL needs no dedup.
func supplyChainRuntimeContextClosureScopes(repositoryIDs []string) []string {
	seen := make(map[string]struct{}, 2*len(repositoryIDs))
	out := make([]string, 0, 2*len(repositoryIDs))
	for _, id := range repositoryIDs {
		if id = strings.TrimSpace(id); id == "" {
			continue
		}
		for _, scopeID := range []string{id, scope.GitRepositoryScopePrefix + id} {
			if _, dup := seen[scopeID]; dup {
				continue
			}
			seen[scopeID] = struct{}{}
			out = append(out, scopeID)
		}
	}
	return out
}

// buildSelectSupplyChainImpactRuntimeContextQuery assembles the UNION ALL
// production shape (#11447 Plan C): one scope-closure arm over all four
// kinds plus one bounded outside-closure arm per kind. Kept beside the
// shared decoder it renders so the byte-identical fragments stay in one
// file; the store owns only the assembled constant and its contract docs.
func buildSelectSupplyChainImpactRuntimeContextQuery() string {
	decoder := supplyChainRuntimeRepositoryDecoderJoin(
		"fact.payload",
		"fact.scope_id",
		"runtime_repository",
	)
	arms := make([]string, 0, 1+len(RuntimeContextFactKinds))
	arms = append(arms, fmt.Sprintf(
		selectSupplyChainImpactRuntimeContextArmTemplate,
		decoder,
		supplyChainRuntimeContextKindList(),
		"scope.scope_id = ANY($4::text[])",
	))
	for _, kind := range RuntimeContextFactKinds {
		arms = append(arms, fmt.Sprintf(
			selectSupplyChainImpactRuntimeContextArmTemplate,
			decoder,
			"fact.fact_kind = '"+kind+"'",
			"NOT (fact.scope_id = ANY($4::text[]))",
		))
	}
	return strings.Join(arms, "\nUNION ALL\n")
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
	keyExpr := func(key string) string {
		raw := factAlias + `.payload->'labels'->>'` + key + `'`
		norm := `LOWER(BTRIM(` + raw + `))`
		return `WHEN jsonb_typeof(` + factAlias + `.payload->'labels') = 'object'
       AND jsonb_typeof(` + factAlias + `.payload->'labels'->'` + key + `') = 'string'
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

// supplyChainKubernetesNamespaceLatestActiveSQL selects the latest active
// kubernetes_live.namespace fact per (cluster_id, namespace) ordered by
// (observed_at DESC, fact_id DESC). Filtering ingestion_scopes by
// scope_kind = 'cluster' confines fact_records_scope_generation_idx probes to
// active cluster scopes even at thousands of repository/cloud scopes. The
// canonical_env <> ” check MUST stay outside DISTINCT ON so a newer unbound
// namespace snapshot supersedes an older labeled snapshot instead of
// resurrecting a stale environment.
func supplyChainKubernetesNamespaceLatestActiveSQL(extraWhere string) string {
	return `
    SELECT ns_ranked.cluster_id,
           ns_ranked.namespace,
           ns_ranked.ns_scope_id,
           ns_ranked.canonical_env
    FROM (
      SELECT BTRIM(ns_fact.payload->>'cluster_id') AS cluster_id,
             BTRIM(ns_fact.payload->>'namespace') AS namespace,
             ns_fact.scope_id AS ns_scope_id,
             ` + supplyChainKubernetesNamespaceCanonicalEnvSQL("ns_fact") + ` AS canonical_env,
             ROW_NUMBER() OVER (
               PARTITION BY BTRIM(ns_fact.payload->>'cluster_id'),
                            BTRIM(ns_fact.payload->>'namespace')
               ORDER BY ns_fact.observed_at DESC,
                        ns_fact.fact_id DESC
             ) AS ns_rank
      FROM ingestion_scopes AS ns_scope
      JOIN scope_generations AS ns_generation
        ON ns_generation.scope_id = ns_scope.scope_id
       AND ns_generation.generation_id = ns_scope.active_generation_id
      JOIN fact_records AS ns_fact
        ON ns_fact.scope_id = ns_scope.scope_id
       AND ns_fact.generation_id = ns_scope.active_generation_id
      WHERE ns_scope.scope_kind = 'cluster'
        AND ns_scope.active_generation_id IS NOT NULL
        AND ns_generation.status = 'active'
        AND ns_fact.fact_kind = '` + kubernetesNamespaceFactKindQuery + `'
        AND ns_fact.is_tombstone = FALSE
        AND jsonb_typeof(ns_fact.payload->'cluster_id') = 'string'
        AND BTRIM(ns_fact.payload->>'cluster_id') <> ''
        AND jsonb_typeof(ns_fact.payload->'namespace') = 'string'
        AND BTRIM(ns_fact.payload->>'namespace') <> ''` + extraWhere + `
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
            OR ns_scope.scope_id = ANY(%[5]s::text[])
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
