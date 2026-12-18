// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// documentationRepositoryScopeLookupSelect and
// documentationRepositoryScopeLookupPredicate find the ingestion scope behind
// one repository anchor. ingestion_scopes is a hundreds-of-rows table, so the
// parenthesized four-way OR with LIMIT 2 is a bounded probe, never a corpus
// scan. LIMIT 2 exists so an ambiguous name or bare repository id stays
// ambiguous instead of silently picking a winner.
//
// Parameters ($1, $2, $3) are (raw, canonicalRepoID, gitScopeID) from
// documentationRepositoryScopeLookupArgs so bare repo ids like r_<hash> match
// repository:<id> and git-repository-scope:repository:<id> unambiguously
// (#11825). When scoped-token authorization applies, the scope grant clause is
// ANDed after the parenthesized match predicate so ungranted scopes neither
// resolve nor cause ambiguity against granted scopes.
const (
	documentationRepositoryScopeLookupSelect = `SELECT scope_id,
	COALESCE(
		NULLIF(payload->>'repo', ''),
		NULLIF(payload->>'repo_id', ''),
		NULLIF(source_key, ''),
		CASE
			WHEN scope_id LIKE '` + querycontract.GitRepositoryScopePrefix + `%'
				THEN substr(scope_id, length('` + querycontract.GitRepositoryScopePrefix + `') + 1)
			ELSE scope_id
		END
	)
FROM ingestion_scopes
WHERE `
	documentationRepositoryScopeLookupPredicate = `(scope_id IN ($1, $2, $3)
   OR source_key IN ($1, $2)
   OR payload->>'repo' IN ($1, $2)
   OR payload->>'repo_id' IN ($1, $2))`
)

func buildDocumentationRepositoryScopeLookupSQL(
	repository string,
	allowedRepositoryIDs []string,
	allowedScopeIDs []string,
) (string, []any) {
	raw, repoID, gitScopeID := documentationRepositoryScopeLookupArgs(repository)
	args := []any{raw, repoID, gitScopeID}
	clauses := []string{documentationRepositoryScopeLookupPredicate}
	if documentationAuthorizationApplies(allowedRepositoryIDs, allowedScopeIDs) {
		clauses, args = appendDocumentationScopeGrantClause(
			clauses,
			args,
			"ingestion_scopes.scope_id",
			"ingestion_scopes",
			allowedRepositoryIDs,
			allowedScopeIDs,
		)
	}
	return documentationRepositoryScopeLookupSelect + strings.Join(clauses, "\n  AND ") + "\nLIMIT 2", args
}

// documentationRepositoryScopeLookupArgs derives the (raw, canonicalRepoID,
// gitScopeID) candidates probed against ingestion_scopes. A bare repository id
// (such as r_<hash>, carrying no colon prefix) expands to repository:<id> and
// git-repository-scope:repository:<id>. A caller that already passed a
// git-repository-scope: id probes only that exact scope id so it cannot collide
// with sibling @ref scopes.
func documentationRepositoryScopeLookupArgs(repository string) (string, string, string) {
	switch {
	case strings.HasPrefix(repository, querycontract.GitRepositoryScopePrefix):
		return repository, repository, repository
	case strings.HasPrefix(repository, "repository:"):
		return repository, repository, querycontract.GitRepositoryScopePrefix + repository
	case !strings.Contains(repository, ":"):
		repoID := "repository:" + repository
		return repository, repoID, querycontract.GitRepositoryScopePrefix + repoID
	default:
		return repository, repository, querycontract.GitRepositoryScopePrefix + repository
	}
}

// resolveDocumentationRepositoryScope binds a scope-less documentation-facts
// filter to its repository's scope before SQL is built (#7098). A name-form
// repository (or any repository value that names exactly one ingestion scope)
// becomes a ScopeID read, which binds through the scope's active generation
// scalar subquery over the keyset index, instead of an active_join that probes
// every ingestion scope while its payload containment matches zero rows.
//
// The rewrite is conservative: an already-scoped filter needs no lookup, an
// ambiguous or unknown repository keeps the filter byte-identical, and a
// lookup failure keeps the current SQL rather than failing the read. The
// repository anchor itself is canonicalized to the scope's stored id only when
// the caller did not already name the scope id, so id-form callers see no
// change at all. A repository combined with a service, target, or explicit
// generation anchor stays untouched: those anchors shadow the repository in
// the SQL, so binding a scope would silently narrow result content.
func resolveDocumentationRepositoryScope(
	ctx context.Context,
	store db.ReadStore,
	filter documentationFactFilter,
) (documentationFactFilter, bool) {
	if strings.TrimSpace(filter.ScopeID) != "" {
		return filter, false
	}
	if strings.TrimSpace(filter.ServiceID) != "" ||
		strings.TrimSpace(filter.TargetID) != "" ||
		strings.TrimSpace(filter.GenerationID) != "" {
		return filter, false
	}
	repository := strings.TrimSpace(filter.Repository)
	if repository == "" {
		return filter, false
	}
	query, args := buildDocumentationRepositoryScopeLookupSQL(
		repository,
		filter.AllowedRepositoryIDs,
		filter.AllowedScopeIDs,
	)
	rows, err := store.QueryContext(ctx, query, args...)
	if err != nil {
		return filter, false
	}
	defer func() { _ = rows.Close() }()
	type scopeMatch struct {
		scopeID   string
		canonical string
	}
	matches := make([]scopeMatch, 0, 2)
	for rows.Next() {
		var match scopeMatch
		if err := rows.Scan(&match.scopeID, &match.canonical); err != nil {
			return filter, false
		}
		matches = append(matches, match)
	}
	if err := rows.Err(); err != nil || len(matches) != 1 {
		return filter, false
	}
	match := matches[0]
	filter.ScopeID = match.scopeID
	if repository != match.scopeID && match.canonical != "" && match.canonical != repository {
		filter.Repository = match.canonical
	}
	return filter, true
}

// documentationFactsUsesFleetLateral reports whether an active_join
// documentation facts or search read without repository/service/target anchors
// carries a fleet-wide text or metadata filter (q, source_system, space_key,
// or document_class). Driving these reads from the small documentation/repo
// subset of ingestion_scopes via CROSS JOIN LATERAL lets PostgreSQL stop early
// after limit+offset+1 rows instead of scanning and sorting every active
// documentation fact across every ingestion scope (#12265).
func documentationFactsUsesFleetLateral(
	bindingForm string,
	targetRefs []querycontract.DocumentationTargetRef,
	filter documentationFactFilter,
) bool {
	if bindingForm != documentationFactBindingActiveJoin || len(targetRefs) > 0 {
		return false
	}
	return strings.TrimSpace(filter.Query) != "" ||
		strings.TrimSpace(filter.SourceSystem) != "" ||
		strings.TrimSpace(filter.SpaceKey) != "" ||
		strings.TrimSpace(filter.DocumentClass) != ""
}

// buildDocumentationFactsFleetLateralSQL builds a scope-driven CROSS JOIN
// LATERAL documentation facts/search query that restricts ingestion_scopes to
// canonical documentation and default-branch repository scope kinds (excluding
// non-canonical repository_ref ref-overlay snapshots per scope.KindRepositoryRef
// #5393/#5417, which remain readable via explicit scope_id), uses only columns
// granted to eshu_api_findings_read (scope_id, active_generation_id,
// scope_kind, payload), orders deterministically in scope-major order
// (dedicated documentation scopes before repository scopes, scope_id DESC, and
// observed_at DESC, fact_id DESC within each scope), and bounds each lateral
// probe to limit+offset+1 for lossless multi-page pagination across scopes
// (#12265).
// The lateral fact_records scan below intentionally carries no fact_kind
// or domain_family predicate of its own (#11944): it renders the caller's
// clauses verbatim, and its only caller (buildDocumentationFactsSQL) always
// supplies a closed fact_kind clause with the matching domain_family
// pruning clause, so the composed statement is exactly pruned while this
// clause-driven helper stays open in isolation.
func buildDocumentationFactsFleetLateralSQL(
	clauses []string,
	args []any,
	limit int,
	offset int,
) (string, []any) {
	if offset < 0 {
		offset = 0
	}
	innerLimit := math.MaxInt
	if offset <= math.MaxInt-limit-1 {
		innerLimit = limit + offset + 1
	}
	args = append(args, innerLimit, limit+1, offset)
	innerLimitParam := len(args) - 2
	outerLimitParam := len(args) - 1
	offsetParam := len(args)

	lateralClauses := make([]string, 0, len(clauses)+2)
	lateralClauses = append(
		lateralClauses,
		"fact_records.scope_id = ingestion_scopes.scope_id",
		"fact_records.generation_id = ingestion_scopes.active_generation_id",
	)
	lateralClauses = append(lateralClauses, clauses...)

	return fmt.Sprintf(`
SELECT matched.payload
FROM (
  SELECT ingestion_scopes.scope_id,
         ingestion_scopes.active_generation_id,
         ingestion_scopes.scope_kind,
         ingestion_scopes.payload
  FROM ingestion_scopes
  WHERE ingestion_scopes.active_generation_id IS NOT NULL
    AND ingestion_scopes.scope_kind IN ('documentation_source', 'documentation', 'repository')
  ORDER BY (ingestion_scopes.scope_kind IN ('documentation_source', 'documentation')) DESC,
           ingestion_scopes.scope_id DESC
) AS ingestion_scopes
CROSS JOIN LATERAL (
  SELECT %s AS payload
  FROM fact_records
  WHERE %s
  ORDER BY fact_records.observed_at DESC, fact_records.fact_id DESC
  LIMIT $%d
) AS matched
LIMIT $%d OFFSET $%d
`, documentationTargetFactSelect, strings.Join(lateralClauses, " AND "), innerLimitParam, outerLimitParam, offsetParam), args
}
