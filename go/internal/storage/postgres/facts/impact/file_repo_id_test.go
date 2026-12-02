// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factimpact

import (
	"slices"
	"strings"
	"testing"
)

func TestFileRepoIDUsesRecursiveLooseIndexScanAndActiveProbe(t *testing.T) {
	t.Parallel()

	branch := branchNamed(t, "file_repo_id")
	if branch.Shape != ShapeKeyProbe || branch.ProbeKey != "repo_id" || branch.Anchor != IndexJSTSReachabilityRepoFile {
		t.Fatalf("metadata = shape:%s key:%s anchor:%s, want key_probe/repo_id/%s",
			branch.Shape, branch.ProbeKey, branch.Anchor, IndexJSTSReachabilityRepoFile)
	}
	if !slices.Equal(branch.Params, []Param{FileRepositoryIDs}) || !slices.Equal(branch.RunWhen, []Param{FileRepositoryIDs}) {
		t.Fatalf("Params=%v RunWhen=%v, want [FileRepositoryIDs]", branch.Params, branch.RunWhen)
	}
	for _, want := range []string{
		"WITH RECURSIVE repos(repo_id) AS MATERIALIZED (",
		"SELECT DISTINCT r",
		"FROM unnest($1::text[]) AS t(r)",
		"WHERE r IS NOT NULL",
		"repo_scopes(repo_id, scope_id) AS (",
		"ORDER BY fact.scope_id ASC LIMIT 1",
		"AND fact.scope_id > rs.scope_id",
		"active_pairs AS MATERIALIZED (",
		"JOIN scope_generations AS generation",
		"scope.active_generation_id IS NOT NULL",
		"generation.status = 'active'",
		"fact.payload->>'repo_id' = ap.repo_id",
		"fact.scope_id = ap.scope_id",
		"fact.generation_id = ap.active_generation_id",
		"OFFSET 0",
		JSTSLanguagePredicate,
	} {
		if !strings.Contains(branch.SQL, want) {
			t.Errorf("file_repo_id SQL missing %q:\n%s", want, branch.SQL)
		}
	}
	if strings.Contains(branch.SQL, "image://derived/%") {
		t.Errorf("standard file_repo_id SQL must not exclude image://derived/%%:\n%s", branch.SQL)
	}
	if strings.Contains(branch.SQL, "\nLIMIT ") {
		t.Errorf("file_repo_id SQL must not carry a top-level LIMIT:\n%s", branch.SQL)
	}
}

func TestProtectedStaticBranchesFileRepoIDExcludesDerivedScopes(t *testing.T) {
	t.Parallel()

	standard := Branches()
	protected := ProtectedStaticBranches()
	if len(protected) != len(standard) {
		t.Fatalf("len(ProtectedStaticBranches()) = %d, want %d", len(protected), len(standard))
	}

	var foundFileRepoID bool
	for i := range standard {
		if standard[i].Name != protected[i].Name {
			t.Fatalf("branch %d name = %s, want %s", i, protected[i].Name, standard[i].Name)
		}
		if standard[i].Name == "file_repo_id" {
			foundFileRepoID = true
			if !strings.Contains(protected[i].SQL, "AND scope.scope_id NOT LIKE 'image://derived/%'") {
				t.Errorf("protected file_repo_id must filter scope.scope_id NOT LIKE 'image://derived/%%' in active_pairs:\n%s", protected[i].SQL)
			}
			// Guard against naive strings.Replace corrupting the repos CTE WHERE clause.
			reposCTE, _, ok := strings.Cut(protected[i].SQL, "repo_scopes(")
			if !ok {
				t.Fatalf("protected file_repo_id missing repo_scopes CTE:\n%s", protected[i].SQL)
			}
			if strings.Contains(reposCTE, "fact.scope_id") || strings.Contains(reposCTE, "image://derived/%") {
				t.Errorf("protected file_repo_id corrupted repos CTE with fact.scope_id replacement:\n%s", reposCTE)
			}
			continue
		}
		want := strings.Replace(standard[i].SQL, "    WHERE ", `    WHERE fact.scope_id NOT LIKE 'image://derived/%'
      AND fact.fact_kind NOT IN ('vulnerability.cve', 'vulnerability.affected_package',
                                 'vulnerability.affected_product', 'vulnerability.epss_score',
                                 'vulnerability.known_exploited')
      AND `, 1)
		if protected[i].SQL != want {
			t.Errorf("protected branch %s SQL changed unexpectedly", standard[i].Name)
		}
	}
	if !foundFileRepoID {
		t.Fatal("file_repo_id branch not found in ProtectedStaticBranches()")
	}
}
