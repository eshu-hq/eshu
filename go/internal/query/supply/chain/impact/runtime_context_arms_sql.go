// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/scope"
)

// supplyChainRuntimeContextExceptionIndexName is the partial index holding
// every runtime-context fact whose decoded repository is not pinned to its
// own envelope scope (#12445). Migration
// 476_fact_records_runtime_context_exception_idx.sql creates it with
// supplyChainRuntimeContextExceptionPredicate("") as its predicate.
const supplyChainRuntimeContextExceptionIndexName = "fact_records_runtime_context_exception_idx"

// supplyChainRuntimeContextExceptionPredicate renders the exception predicate
// on a column prefix (empty for the index DDL, "fact." for the query arm). The
// planner proves a partial index from a query only when the expression trees
// match, so both sides render from this one function and
// TestRuntimeContextExceptionMigrationMatchesPredicate pins the migration
// bytes to it.
//
// It is a NULL-free superset of "an outside-closure row that can still decode
// to a candidate and that the ci seek arm does not serve". A row is not an
// exception only when the decoder (supplyChainRuntimeRepositoryDecoderJoin)
// provably returns a repository D whose closure holds the envelope (scope_id
// equals D or 'git-repository-scope:' || D, so D in $1 puts the envelope in
// $4), or, for reducer_ci_cd_run_correlation, D equals the raw
// payload->>'repository_id' (so the seek arm finds it). Every other shape is
// an exception: a direct anchor that differs from the envelope, a payload
// scope_id that differs from the envelope, a space-padded envelope or git
// suffix, or related_scope_ids under an envelope that does not decode as a
// repository. The outer COALESCE(..., TRUE) keeps a NULL result inside the
// index: a false positive only grows the index, a false negative drops a row.
//
// BTRIM here and in the decoder strips spaces only; tabs and other whitespace
// survive, which is why the closure carries raw candidates too
// (supplyChainRuntimeContextClosureScopes).
func supplyChainRuntimeContextExceptionPredicate(prefix string) string {
	p := prefix
	direct := func(key string) string {
		return `NULLIF(BTRIM(CASE WHEN jsonb_typeof(` + p + `payload->'` + key + `') = 'string' THEN ` +
			p + `payload->>'` + key + `' END), '') IS NOT NULL`
	}
	mismatch := func(key string) string {
		trimmed := `BTRIM(` + p + `payload->>'` + key + `')`
		return p + `scope_id <> ` + trimmed + `
          AND ` + p + `scope_id <> ('git-repository-scope:' || ` + trimmed + `)`
	}
	return `COALESCE(
      CASE
        WHEN ` + direct("repository_id") + `
          THEN ` + mismatch("repository_id") + `
          AND NOT (` + p + `fact_kind = '` + cicdRunCorrelationFactKind + `'
                   AND ` + p + `payload->>'repository_id' = BTRIM(` + p + `payload->>'repository_id'))
        WHEN ` + direct("repo_id") + `
          THEN ` + mismatch("repo_id") + `
        ELSE COALESCE(jsonb_typeof(` + p + `payload->'scope_id') = 'string'
                      AND BTRIM(` + p + `payload->>'scope_id') <> ''
                      AND BTRIM(` + p + `payload->>'scope_id') <> ` + p + `scope_id, FALSE)
          OR ` + p + `scope_id <> BTRIM(` + p + `scope_id)
          OR (` + p + `scope_id LIKE 'git-repository-scope:%'
              AND SUBSTRING(` + p + `scope_id FROM 22) <> BTRIM(SUBSTRING(` + p + `scope_id FROM 22)))
          OR COALESCE(` + p + `payload->'related_scope_ids' IS NOT NULL
                      AND NOT (` + p + `scope_id LIKE 'repository:%'
                               OR (` + p + `scope_id LIKE 'git-repository-scope:%'
                                   AND BTRIM(SUBSTRING(` + p + `scope_id FROM 22)) <> '')), FALSE)
      END,
      TRUE)`
}

// supplyChainRuntimeContextGrantAndMembership is the grant predicate and the
// final decoded-membership predicate every arm shares byte for byte. Scoped
// callers require the decoded repository or the direct ingestion scope to be
// granted; the decoded repository must be a candidate.
const supplyChainRuntimeContextGrantAndMembership = `
  AND (
        (
          COALESCE(cardinality($2::text[]), 0) = 0
          AND COALESCE(cardinality($3::text[]), 0) = 0
        )
        OR runtime_repository.repository_id = ANY($2::text[])
        OR fact.scope_id = ANY($3::text[])
      )
  AND runtime_repository.repository_id = ANY($1::text[])`

// selectSupplyChainImpactRuntimeContextClosureArmTemplate is the scope-closure
// arm (the C1-proven #11447 shape): envelope scope in the closure $4, all four
// kinds. %[1]s is the decoder lateral, %[2]s the inline kind list.
const selectSupplyChainImpactRuntimeContextClosureArmTemplate = `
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
%[1]s
WHERE %[2]s
  AND fact.domain_family = 'reducer_derived'
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND (scope.scope_id = ANY($4::text[]))` + supplyChainRuntimeContextGrantAndMembership

// selectSupplyChainImpactRuntimeContextFactFirstArmTemplate is an
// outside-closure arm that reads fact_records first behind an OFFSET 0 fence
// (#12445), so the planner seeks the arm's partial index instead of looping
// every active scope through fact_records_scope_generation_idx. %[1]s is the
// decoder lateral, %[2]s the kind predicate, %[3]s the arm prefilter.
const selectSupplyChainImpactRuntimeContextFactFirstArmTemplate = `
SELECT fact.fact_kind,
       fact.scope_id,
       fact.payload,
       runtime_repository.repository_id
FROM (
  SELECT fact.fact_kind,
         fact.scope_id,
         fact.generation_id,
         fact.payload
  FROM fact_records AS fact
  WHERE %[2]s
    AND fact.domain_family = 'reducer_derived'
    AND fact.is_tombstone = FALSE
    AND NOT (fact.scope_id = ANY($4::text[]))
    AND %[3]s
  OFFSET 0
) AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
%[1]s
WHERE generation.status = 'active'` + supplyChainRuntimeContextGrantAndMembership

// supplyChainRuntimeContextCICDSeekPrefilter is the ci seek arm's prefilter:
// the exact payload repository_id that leads
// fact_records_ci_cd_run_correlations_lookup_idx.
const supplyChainRuntimeContextCICDSeekPrefilter = "fact.payload->>'repository_id' = ANY($1::text[])"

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
// candidate set: each candidate, trimmed and raw, plus its
// git-repository-scope envelope form. The raw form matters because the SQL
// decoder's BTRIM strips spaces only, so a tab-padded candidate can still be
// a decoded repository, and the exception predicate treats an envelope equal
// to the decoded repository as served by this closure. Candidates that are
// empty after a space trim can never be decoded and are dropped. The closure
// arm probes this set and the outside arms exclude it, so the arms stay
// disjoint.
func supplyChainRuntimeContextClosureScopes(repositoryIDs []string) []string {
	seen := make(map[string]struct{}, 4*len(repositoryIDs))
	out := make([]string, 0, 2*len(repositoryIDs))
	add := func(id string) {
		for _, scopeID := range []string{id, scope.GitRepositoryScopePrefix + id} {
			if _, dup := seen[scopeID]; dup {
				continue
			}
			seen[scopeID] = struct{}{}
			out = append(out, scopeID)
		}
	}
	for _, raw := range repositoryIDs {
		if strings.Trim(raw, " ") == "" {
			continue
		}
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			add(trimmed)
		}
		add(raw)
	}
	return out
}

// buildSelectSupplyChainImpactRuntimeContextQuery assembles the UNION ALL
// production shape (#12445): the scope-closure arm over all four kinds, the
// reducer_ci_cd_run_correlation seek arm on the indexed payload repository_id,
// and one exception arm over supplyChainRuntimeContextExceptionIndexName. The
// arms are disjoint (in closure / outside and seek match / outside, no seek
// match, exception), and every other row decodes to a repository whose
// closure holds its own envelope, so it cannot match $1.
func buildSelectSupplyChainImpactRuntimeContextQuery() string {
	decoder := supplyChainRuntimeRepositoryDecoderJoin(
		"fact.payload",
		"fact.scope_id",
		"runtime_repository",
	)
	closure := fmt.Sprintf(
		selectSupplyChainImpactRuntimeContextClosureArmTemplate,
		decoder,
		supplyChainRuntimeContextKindList(),
	)
	cicdSeek := fmt.Sprintf(
		selectSupplyChainImpactRuntimeContextFactFirstArmTemplate,
		decoder,
		"fact.fact_kind = '"+cicdRunCorrelationFactKind+"'",
		supplyChainRuntimeContextCICDSeekPrefilter,
	)
	exception := fmt.Sprintf(
		selectSupplyChainImpactRuntimeContextFactFirstArmTemplate,
		decoder,
		supplyChainRuntimeContextKindList(),
		supplyChainRuntimeContextExceptionPredicate("fact.")+`
    AND (fact.fact_kind <> '`+cicdRunCorrelationFactKind+`'
         OR (`+supplyChainRuntimeContextCICDSeekPrefilter+`) IS NOT TRUE)`,
	)
	return strings.Join([]string{closure, cicdSeek, exception}, "\nUNION ALL\n")
}
