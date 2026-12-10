// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codeowners

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// codeownersOwnershipGraphQuery is one bounded graph read (Cypher plus its
// params) behind the ownership list. The Cypher field is exported for the
// staying queryplan production-binding test, which pins the exact emitted
// text through this package; everything else about the type stays
// family-local.
type codeownersOwnershipGraphQuery struct {
	Cypher string
	params map[string]any
}

const codeownersOwnershipMatch = `MATCH (repo:Repository {id: $repo_id})-[rel:DECLARES_CODEOWNER]->(team:CodeownerTeam)
WHERE team.ref IS NOT NULL AND team.ref <> ''
  AND rel.pattern IS NOT NULL AND rel.pattern <> ''
  AND rel.source_path IS NOT NULL AND rel.source_path <> ''`

const codeownersOwnershipReturn = `RETURN rel.pattern AS pattern,
       rel.source_path AS source_path,
       rel.order_index AS order_index,
       team.ref AS owner_ref
ORDER BY rel.order_index, rel.pattern, team.ref
LIMIT $limit`

// OwnershipCyphers builds the bounded graph reads for
// GET /api/v0/codeowners/ownership (issue #5419 Phase 4).
//
// It is exported for the staying queryplan production-binding test, which
// pins the exact emitted Cypher; the handler calls it directly.
//
// The graph anchors on the Repository.id uniqueness constraint
// (repository_id, nornicdb_repository_id_lookup index,
// go/internal/graph/schema_tables.go) and walks the Phase 3
// DECLARES_CODEOWNER edge Repository -[:DECLARES_CODEOWNER]-> CodeownerTeam
// (go/internal/storage/cypher/canonical_codeowners_edges.go). CodeownerTeam.ref
// is separately uniqueness-constrained (codeowner_team_ref,
// nornicdb_codeowner_team_ref_lookup), so both traversal endpoints resolve
// through an index rather than a label scan.
//
// Ordering is deterministic on (rel.order_index, rel.pattern, team.ref): one
// repository can declare the same pattern with more than one owner token,
// which the reducer materializes as sibling DECLARES_CODEOWNER edges sharing
// order_index and pattern but differing only in the target team.ref
// (buildCodeownersOwnershipRowMap in canonical_codeowners_edges.go), so
// team.ref is required as the final tie-breaker for an unambiguous keyset
// cursor. A cursor page uses three disjoint predicates whose union is the
// lexicographic keyset suffix. The pinned NornicDB 1.1.11 image evaluates the
// equivalent mixed OR predicate incorrectly, so the handler executes these
// individually and merges their bounded results.
// A page without a cursor remains one query and omits cursor parameters.
//
// Expected cardinality: one repository's CODEOWNERS declarations, bounded by
// the caller's limit (max 200, codeownersOwnershipMaxLimit). Each cursor branch
// returns at most limit rows. With the API's limit+1 truncation probe and
// maximum page size of 200, the merge holds at most 603 rows.
func OwnershipCyphers(
	repoID string,
	afterOrderIndex int,
	afterPattern string,
	afterRef string,
	limit int,
) []codeownersOwnershipGraphQuery {
	baseParams := map[string]any{
		"repo_id": repoID,
		"limit":   limit,
	}
	if afterOrderIndex == codeownersOwnershipNoCursor {
		return []codeownersOwnershipGraphQuery{{
			Cypher: codeownersOwnershipMatch + "\n" + codeownersOwnershipReturn,
			params: baseParams,
		}}
	}

	queries := make([]codeownersOwnershipGraphQuery, 0, 3)
	queries = append(queries, codeownersOwnershipCursorQuery(
		baseParams,
		"rel.order_index > $after_order_index",
		map[string]any{"after_order_index": afterOrderIndex},
	))
	queries = append(queries, codeownersOwnershipCursorQuery(
		baseParams,
		"rel.order_index = $after_order_index AND rel.pattern > $after_pattern",
		map[string]any{
			"after_order_index": afterOrderIndex,
			"after_pattern":     afterPattern,
		},
	))
	queries = append(queries, codeownersOwnershipCursorQuery(
		baseParams,
		"rel.order_index = $after_order_index AND rel.pattern = $after_pattern AND team.ref > $after_ref",
		map[string]any{
			"after_order_index": afterOrderIndex,
			"after_pattern":     afterPattern,
			"after_ref":         afterRef,
		},
	))
	return queries
}

func codeownersOwnershipCursorQuery(
	baseParams map[string]any,
	predicate string,
	cursorParams map[string]any,
) codeownersOwnershipGraphQuery {
	params := make(map[string]any, len(baseParams)+len(cursorParams))
	for key, value := range baseParams {
		params[key] = value
	}
	for key, value := range cursorParams {
		params[key] = value
	}
	return codeownersOwnershipGraphQuery{
		Cypher: codeownersOwnershipMatch + "\n  AND " + predicate + "\n" + codeownersOwnershipReturn,
		params: params,
	}
}

// LastMatchOwnerCypher builds the single-row Cypher the precedence
// resolver (ownership_precedence.go) uses to find a repository's effective
// CODEOWNERS default co-owners: catch-all rules ("*" or "/*") take precedence
// over narrower path overrides regardless of rule order, with the highest
// order_index catch-all line winning when multiple catch-all lines exist, and
// falling back to the highest order_index non-wildcard rule only when no
// catch-all rule exists. collect(DISTINCT team.ref) returns all co-owners
// declared on that winning rule in one single-clause query.
//
// This is deliberately a separate, descending-order, LIMIT-1 query rather than
// reusing the paginated ascending-order OwnershipCyphers list: the winning
// rule can be arbitrarily far past the first page a caller happens to have
// fetched, so only a dedicated DESC-ordered read finds it correctly. Same
// Repository.id anchor and non-null guards as OwnershipCyphers; pattern ASC
// breaks a tie between two patterns sharing the same order_index
// deterministically, and the caller sorts/deduplicates owner_refs in Go.
//
// It is exported for the staying queryplan production-binding test, which
// pins the exact emitted Cypher; the precedence resolver calls it directly.
func LastMatchOwnerCypher(repoID string) (string, map[string]any) {
	params := map[string]any{"repo_id": repoID}
	return `MATCH (repo:Repository {id: $repo_id})-[rel:DECLARES_CODEOWNER]->(team:CodeownerTeam)
WHERE team.ref IS NOT NULL AND team.ref <> ''
  AND rel.pattern IS NOT NULL AND rel.pattern <> ''
  AND rel.source_path IS NOT NULL AND rel.source_path <> ''
RETURN CASE WHEN rel.pattern IN ['*', '/*'] THEN 1 ELSE 0 END AS is_catch_all,
       rel.order_index AS order_index,
       rel.pattern AS pattern,
       collect(DISTINCT team.ref) AS owner_refs
ORDER BY is_catch_all DESC, order_index DESC, pattern ASC
LIMIT 1`, params
}

// BulkOwnershipReposByOwnerCypher builds the single-clause bounded Cypher that
// finds repositories declaring ownerRef in CODEOWNERS. It anchors directly on
// CodeownerTeam.ref's uniqueness constraint (codeowner_team_ref,
// nornicdb_codeowner_team_ref_lookup), applies optional repository_ids, keyset
// cursor, and scoped-grant predicates, and returns distinct repositories in
// deterministic repo.id ASC order bounded by $limit.
func BulkOwnershipReposByOwnerCypher(
	ownerRef string,
	repoIDs []string,
	afterRepoID string,
	access querycontract.RepositoryAccessFilter,
	limit int,
) (string, map[string]any) {
	params := map[string]any{
		"owner_ref": ownerRef,
		"limit":     limit,
	}
	var b strings.Builder
	b.WriteString("MATCH (team:CodeownerTeam {ref: $owner_ref})<-[rel:DECLARES_CODEOWNER]-(repo:Repository)\n")
	b.WriteString("WHERE repo.id IS NOT NULL AND repo.id <> ''\n")
	b.WriteString("  AND rel.pattern IS NOT NULL AND rel.pattern <> ''\n")
	b.WriteString("  AND rel.source_path IS NOT NULL AND rel.source_path <> ''")
	if len(repoIDs) > 0 {
		b.WriteString("\n  AND repo.id IN $repo_ids")
		params["repo_ids"] = repoIDs
	}
	if afterRepoID != "" {
		b.WriteString("\n  AND repo.id > $after_repository_id")
		params["after_repository_id"] = afterRepoID
	}
	if pred := access.GraphPredicate("repo"); pred != "" {
		b.WriteString("\n " + pred)
	}
	b.WriteString("\nRETURN repo.id AS repository_id,\n       repo.name AS repository_name,\n       count(rel) AS edge_count\nORDER BY repo.id ASC\nLIMIT $limit")
	return b.String(), access.GraphParams(params)
}

// BulkOwnershipReposCypher builds the single-clause bounded Cypher that pages
// repositories carrying DECLARES_CODEOWNER edges in deterministic repo.id ASC
// order, with optional keyset cursor and fail-closed scoped-grant filtering.
func BulkOwnershipReposCypher(
	afterRepoID string,
	access querycontract.RepositoryAccessFilter,
	limit int,
) (string, map[string]any) {
	params := map[string]any{
		"limit": limit,
	}
	var b strings.Builder
	b.WriteString("MATCH (repo:Repository)-[rel:DECLARES_CODEOWNER]->(team:CodeownerTeam)\n")
	b.WriteString("WHERE repo.id IS NOT NULL AND repo.id <> ''\n")
	b.WriteString("  AND team.ref IS NOT NULL AND team.ref <> ''\n")
	b.WriteString("  AND rel.pattern IS NOT NULL AND rel.pattern <> ''\n")
	b.WriteString("  AND rel.source_path IS NOT NULL AND rel.source_path <> ''")
	if afterRepoID != "" {
		b.WriteString("\n  AND repo.id > $after_repository_id")
		params["after_repository_id"] = afterRepoID
	}
	if pred := access.GraphPredicate("repo"); pred != "" {
		b.WriteString("\n " + pred)
	}
	b.WriteString("\nRETURN repo.id AS repository_id,\n       repo.name AS repository_name,\n       count(rel) AS edge_count\nORDER BY repo.id ASC\nLIMIT $limit")
	return b.String(), access.GraphParams(params)
}

// BulkOwnershipEdgesForReposCypher builds the single-clause bounded Cypher
// that hydrates DECLARES_CODEOWNER rules for one already-bounded page of
// canonical repository IDs anchored on Repository.id (repository_id constraint).
func BulkOwnershipEdgesForReposCypher(repoIDs []string, edgeLimit int) (string, map[string]any) {
	params := map[string]any{
		"repo_ids": repoIDs,
		"limit":    edgeLimit,
	}
	return `MATCH (repo:Repository)-[rel:DECLARES_CODEOWNER]->(team:CodeownerTeam)
WHERE repo.id IN $repo_ids
  AND team.ref IS NOT NULL AND team.ref <> ''
  AND rel.pattern IS NOT NULL AND rel.pattern <> ''
  AND rel.source_path IS NOT NULL AND rel.source_path <> ''
RETURN repo.id AS repository_id,
       repo.name AS repository_name,
       rel.pattern AS pattern,
       rel.source_path AS source_path,
       rel.order_index AS order_index,
       team.ref AS owner_ref
ORDER BY repo.id ASC, rel.order_index ASC, rel.pattern ASC, team.ref ASC
LIMIT $limit`, params
}

// bulkRepositorySelectorsCypher builds the single batched graph read that
// resolves non-canonical repository selectors (names, org/repo slugs, paths,
// remote URLs) for a bulk repository_ids request under the caller's scoped
// repository access filter.
func bulkRepositorySelectorsCypher(
	selectors []string,
	access querycontract.RepositoryAccessFilter,
	limit int,
) (string, map[string]any) {
	params := map[string]any{
		"selectors": selectors,
		"limit":     limit,
	}
	var b strings.Builder
	b.WriteString("MATCH (r:Repository)\n")
	b.WriteString("WHERE (\n")
	b.WriteString("  r.id IN $selectors\n")
	b.WriteString("  OR r.name IN $selectors\n")
	b.WriteString("  OR r.path IN $selectors\n")
	b.WriteString("  OR r.local_path IN $selectors\n")
	b.WriteString("  OR r.remote_url IN $selectors\n")
	b.WriteString("  OR r.repo_slug IN $selectors\n")
	b.WriteString(")")
	if pred := access.GraphPredicate("r"); pred != "" {
		b.WriteString("\n " + pred)
	}
	b.WriteString("\nRETURN r.id AS id,\n       r.name AS name,\n       r.path AS path,\n       r.local_path AS local_path,\n       r.remote_url AS remote_url,\n       r.repo_slug AS repo_slug\nORDER BY r.id ASC\nLIMIT $limit")
	return b.String(), access.GraphParams(params)
}
