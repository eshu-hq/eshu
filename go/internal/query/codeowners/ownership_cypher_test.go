// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codeowners

import (
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func TestCodeownersOwnershipCypherAnchorsOnRepositoryAndOrdersDeterministically(t *testing.T) {
	t.Parallel()

	queries := OwnershipCyphers("repo-1", -1, "", "", 51)
	if got, want := len(queries), 1; got != want {
		t.Fatalf("query count = %d, want %d without a cursor", got, want)
	}
	cypher, params := queries[0].Cypher, queries[0].params

	for _, fragment := range []string{
		"MATCH (repo:Repository {id: $repo_id})-[rel:DECLARES_CODEOWNER]->(team:CodeownerTeam)",
		"team.ref IS NOT NULL AND team.ref <> ''",
		"rel.pattern IS NOT NULL AND rel.pattern <> ''",
		"rel.source_path IS NOT NULL AND rel.source_path <> ''",
		"RETURN rel.pattern AS pattern",
		"rel.source_path AS source_path",
		"rel.order_index AS order_index",
		"team.ref AS owner_ref",
		"ORDER BY rel.order_index, rel.pattern, team.ref",
		"LIMIT $limit",
	} {
		if !strings.Contains(cypher, fragment) {
			t.Fatalf("cypher = %q, want fragment %q", cypher, fragment)
		}
	}

	if got, want := params["repo_id"], "repo-1"; got != want {
		t.Fatalf("params[repo_id] = %#v, want %#v", got, want)
	}
	if _, ok := params["after_order_index"]; ok {
		t.Fatalf("params contains after_order_index without a cursor: %#v", params)
	}
	if strings.Contains(cypher, "$after_") {
		t.Fatalf("cypher contains cursor predicate without a cursor: %q", cypher)
	}
	if got, want := params["limit"], 51; got != want {
		t.Fatalf("params[limit] = %#v, want %#v", got, want)
	}
}

func TestCodeownersOwnershipCypherThreadsKeysetCursorParams(t *testing.T) {
	t.Parallel()

	queries := OwnershipCyphers("repo-1", 3, "*.go", "@example/team-a", 10)
	if got, want := len(queries), 3; got != want {
		t.Fatalf("query count = %d, want %d with a cursor", got, want)
	}
	wantPredicates := []string{
		"rel.order_index > $after_order_index",
		"rel.order_index = $after_order_index AND rel.pattern > $after_pattern",
		"rel.order_index = $after_order_index AND rel.pattern = $after_pattern AND team.ref > $after_ref",
	}
	for i, query := range queries {
		if !strings.Contains(query.Cypher, wantPredicates[i]) {
			t.Fatalf("query %d = %q, want predicate %q", i, query.Cypher, wantPredicates[i])
		}
		if strings.Contains(query.Cypher, " OR ") || strings.Contains(query.Cypher, "\n  OR ") {
			t.Fatalf("query %d contains NornicDB-incompatible cursor OR: %q", i, query.Cypher)
		}
		if got, want := query.params["after_order_index"], 3; got != want {
			t.Fatalf("query %d after_order_index = %#v, want %#v", i, got, want)
		}
		if got, want := query.params["limit"], 10; got != want {
			t.Fatalf("query %d limit = %#v, want %#v", i, got, want)
		}
	}
	if got, want := queries[1].params["after_pattern"], "*.go"; got != want {
		t.Fatalf("query 1 after_pattern = %#v, want %#v", got, want)
	}
	if got, want := queries[2].params["after_ref"], "@example/team-a"; got != want {
		t.Fatalf("query 2 after_ref = %#v, want %#v", got, want)
	}
}

func TestLastMatchOwnerCypherPrefersCatchAllAndCollectsCoOwners(t *testing.T) {
	t.Parallel()

	cypher, params := LastMatchOwnerCypher("repo-1")
	for _, fragment := range []string{
		"MATCH (repo:Repository {id: $repo_id})-[rel:DECLARES_CODEOWNER]->(team:CodeownerTeam)",
		"team.ref IS NOT NULL AND team.ref <> ''",
		"rel.pattern IS NOT NULL AND rel.pattern <> ''",
		"rel.source_path IS NOT NULL AND rel.source_path <> ''",
		"CASE WHEN rel.pattern IN ['*', '/*'] THEN 1 ELSE 0 END AS is_catch_all",
		"collect(DISTINCT team.ref) AS owner_refs",
		"ORDER BY is_catch_all DESC, order_index DESC, pattern ASC",
		"LIMIT 1",
	} {
		if !strings.Contains(cypher, fragment) {
			t.Fatalf("LastMatchOwnerCypher = %q, want fragment %q", cypher, fragment)
		}
	}
	if got, want := params["repo_id"], "repo-1"; got != want {
		t.Fatalf("params[repo_id] = %#v, want %#v", got, want)
	}
}

func TestBulkOwnershipReposByOwnerCypherShapes(t *testing.T) {
	t.Parallel()

	t.Run("unscoped without optional predicates", func(t *testing.T) {
		t.Parallel()
		cypher, params := BulkOwnershipReposByOwnerCypher(
			"@acme/platform",
			nil,
			"",
			querycontract.RepositoryAccessFilter{AllScopes: true},
			51,
		)
		for _, fragment := range []string{
			"MATCH (team:CodeownerTeam {ref: $owner_ref})<-[rel:DECLARES_CODEOWNER]-(repo:Repository)",
			"repo.id IS NOT NULL AND repo.id <> ''",
			"rel.pattern IS NOT NULL AND rel.pattern <> ''",
			"rel.source_path IS NOT NULL AND rel.source_path <> ''",
			"ORDER BY repo.id ASC",
			"LIMIT $limit",
		} {
			if !strings.Contains(cypher, fragment) {
				t.Fatalf("cypher = %q, want fragment %q", cypher, fragment)
			}
		}
		for _, absent := range []string{"$repo_ids", "$after_repository_id", "$allowed_repository_ids"} {
			if strings.Contains(cypher, absent) {
				t.Fatalf("unscoped unfiltered cypher unexpectedly contains %q: %q", absent, cypher)
			}
		}
		if got, want := params["owner_ref"], "@acme/platform"; got != want {
			t.Fatalf("params[owner_ref] = %#v, want %#v", got, want)
		}
		if got, want := params["limit"], 51; got != want {
			t.Fatalf("params[limit] = %#v, want %#v", got, want)
		}
	})

	t.Run("scoped with repo_ids and cursor", func(t *testing.T) {
		t.Parallel()
		access := querycontract.RepositoryAccessFilter{
			AllowedRepositoryIDs: []string{"repo-a"},
			AllowedScopeIDs:      []string{"scope-a"},
		}
		cypher, params := BulkOwnershipReposByOwnerCypher(
			"@acme/platform",
			[]string{"repo-a", "repo-b"},
			"repo-0",
			access,
			21,
		)
		for _, fragment := range []string{
			"repo.id IN $repo_ids",
			"repo.id > $after_repository_id",
			"repo.id IN $allowed_repository_ids OR repo.id IN $allowed_scope_ids",
		} {
			if !strings.Contains(cypher, fragment) {
				t.Fatalf("scoped cypher = %q, want fragment %q", cypher, fragment)
			}
		}
		if want := []string{"repo-a", "repo-b"}; !reflect.DeepEqual(params["repo_ids"], want) {
			t.Fatalf("params[repo_ids] = %#v, want %#v", params["repo_ids"], want)
		}
		if got, want := params["after_repository_id"], "repo-0"; got != want {
			t.Fatalf("params[after_repository_id] = %#v, want %#v", got, want)
		}
		if !querycontract.GraphParamContains(params, "allowed_repository_ids", "repo-a") {
			t.Fatalf("params missing allowed_repository_ids: %#v", params)
		}
	})
}

func TestBulkOwnershipReposCypherShapes(t *testing.T) {
	t.Parallel()

	t.Run("unscoped without cursor", func(t *testing.T) {
		t.Parallel()
		cypher, params := BulkOwnershipReposCypher("", querycontract.RepositoryAccessFilter{AllScopes: true}, 51)
		for _, fragment := range []string{
			"MATCH (repo:Repository)-[rel:DECLARES_CODEOWNER]->(team:CodeownerTeam)",
			"repo.id IS NOT NULL AND repo.id <> ''",
			"team.ref IS NOT NULL AND team.ref <> ''",
			"rel.pattern IS NOT NULL AND rel.pattern <> ''",
			"rel.source_path IS NOT NULL AND rel.source_path <> ''",
			"ORDER BY repo.id ASC",
			"LIMIT $limit",
		} {
			if !strings.Contains(cypher, fragment) {
				t.Fatalf("cypher = %q, want fragment %q", cypher, fragment)
			}
		}
		if strings.Contains(cypher, "$after_repository_id") || strings.Contains(cypher, "$allowed_repository_ids") {
			t.Fatalf("unscoped cypher unexpectedly contains cursor/scope predicates: %q", cypher)
		}
		if got, want := params["limit"], 51; got != want {
			t.Fatalf("params[limit] = %#v, want %#v", got, want)
		}
	})

	t.Run("scoped with cursor", func(t *testing.T) {
		t.Parallel()
		access := querycontract.RepositoryAccessFilter{
			AllowedRepositoryIDs: []string{"repo-a"},
		}
		cypher, params := BulkOwnershipReposCypher("repo-0", access, 11)
		for _, fragment := range []string{
			"repo.id > $after_repository_id",
			"repo.id IN $allowed_repository_ids OR repo.id IN $allowed_scope_ids",
		} {
			if !strings.Contains(cypher, fragment) {
				t.Fatalf("scoped cypher = %q, want fragment %q", cypher, fragment)
			}
		}
		if got, want := params["after_repository_id"], "repo-0"; got != want {
			t.Fatalf("params[after_repository_id] = %#v, want %#v", got, want)
		}
		if !querycontract.GraphParamContains(params, "allowed_repository_ids", "repo-a") {
			t.Fatalf("params missing allowed_repository_ids: %#v", params)
		}
	})
}

func TestBulkOwnershipEdgesForReposCypherShape(t *testing.T) {
	t.Parallel()

	cypher, params := BulkOwnershipEdgesForReposCypher([]string{"repo-a", "repo-b"}, 10001)
	for _, fragment := range []string{
		"MATCH (repo:Repository)-[rel:DECLARES_CODEOWNER]->(team:CodeownerTeam)",
		"WHERE repo.id IN $repo_ids",
		"team.ref IS NOT NULL AND team.ref <> ''",
		"rel.pattern IS NOT NULL AND rel.pattern <> ''",
		"rel.source_path IS NOT NULL AND rel.source_path <> ''",
		"ORDER BY repo.id ASC, rel.order_index ASC, rel.pattern ASC, team.ref ASC",
		"LIMIT $limit",
	} {
		if !strings.Contains(cypher, fragment) {
			t.Fatalf("cypher = %q, want fragment %q", cypher, fragment)
		}
	}
	if want := []string{"repo-a", "repo-b"}; !reflect.DeepEqual(params["repo_ids"], want) {
		t.Fatalf("params[repo_ids] = %#v, want %#v", params["repo_ids"], want)
	}
	if got, want := params["limit"], 10001; got != want {
		t.Fatalf("params[limit] = %#v, want %#v", got, want)
	}
}
