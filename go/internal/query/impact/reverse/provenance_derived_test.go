// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reverse

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

var unscoped = querycontract.RepositoryAccessFilter{AllScopes: true}

func TestApplyDerivedBuildReposNeverDisplacesExactContainerBuild(t *testing.T) {
	t.Parallel()

	prov := BuildProvenanceFromInvestigation("", []map[string]any{{
		"workload_id": "w", "instance_id": "i", "repo_id": "repo-app",
		"build_repo_id": "repo-image-src", "image_digest": "sha256:abc",
	}}, nil, nil, unscoped)
	if prov.BuildRepo["status"] != "exact" {
		t.Fatalf("precondition: build_repo = %#v, want exact", prov.BuildRepo)
	}
	got := ApplyDerivedBuildRepos(prov, []map[string]any{{"repo_id": "repo-deployer"}}, unscoped)
	if got.BuildRepo["status"] != "exact" || got.BuildRepo["repo_id"] != "repo-image-src" {
		t.Fatalf("build_repo = %#v, want exact container build preserved", got.BuildRepo)
	}
	if _, ok := got.BuildRepo["confidence"]; ok {
		t.Fatalf("exact build_repo gained a derived confidence marker: %#v", got.BuildRepo)
	}
}

func TestApplyDerivedBuildReposFillsUnresolvedWithDerived(t *testing.T) {
	t.Parallel()

	prov := BuildProvenanceFromInvestigation("", nil, nil, nil, unscoped)
	got := ApplyDerivedBuildRepos(prov, []map[string]any{{
		"repo_id": "repo-fn", "repo_name": "org/fn", "match_key": "fn",
		"evidence_refs": []string{".github/workflows/deploy.yml:9"},
	}}, unscoped)
	if got.BuildRepo["status"] != "derived" || got.BuildRepo["confidence"] != "derived" ||
		got.BuildRepo["repo_id"] != "repo-fn" || got.BuildRepo["resolution_path"] != DerivedBuildResolutionPath {
		t.Fatalf("build_repo = %#v, want derived repo-fn", got.BuildRepo)
	}
}

func TestApplyDerivedBuildReposFiltersByGrant(t *testing.T) {
	t.Parallel()

	access := querycontract.RepositoryAccessFilter{AllowedRepositoryIDs: []string{"repo-granted"}}
	prov := BuildProvenanceFromInvestigation("", nil, nil, nil, access)
	got := ApplyDerivedBuildRepos(prov, []map[string]any{{"repo_id": "repo-foreign"}}, access)
	if got.BuildRepo["status"] != "unresolved" {
		t.Fatalf("build_repo = %#v, want ungranted derived repo withheld", got.BuildRepo)
	}
}
