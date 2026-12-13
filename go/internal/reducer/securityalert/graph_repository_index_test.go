// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/graphmodel"
)

func slugRepositoryFact(id, name, slug string) facts.Envelope {
	payload := map[string]any{"graph_id": id, "name": name}
	if slug != "" {
		payload["repo_slug"] = slug
	}
	return facts.Envelope{
		FactID: "repo-" + id, ScopeID: "git://" + id, GenerationID: "g", FactKind: factload.FactKindRepository,
		Payload: payload,
	}
}

// TestSecurityAlertGraphRepositoryResolverFailsClosedAcrossOrgs proves an
// alert for an org-qualified repository the catalog does not hold never
// falls back to a short-name match against a catalog repository carrying a
// different org-qualified slug: other-org/api is unresolved while only
// example-org/api is active, whatever repository_name the alert carries. A
// bare short name still matches when the alert names no org, and a
// qualified alert still matches a catalog repository that carries no slug.
func TestSecurityAlertGraphRepositoryResolverFailsClosedAcrossOrgs(t *testing.T) {
	t.Parallel()

	catalog := []facts.Envelope{
		slugRepositoryFact("repository:r_api00001", "api", "example-org/api"),
		slugRepositoryFact("repository:r_leg00001", "legacy", ""),
	}
	resolved := func(id string) graphmodel.RepositoryResolution {
		return graphmodel.RepositoryResolution{RepositoryID: id, Outcome: graphmodel.RepositoryResolved}
	}
	unresolved := graphmodel.RepositoryResolution{Outcome: graphmodel.RepositoryUnresolved}
	for _, tc := range []struct {
		name, repoID, repoName string
		want                   graphmodel.RepositoryResolution
	}{
		{"other org, no name", "security-alert:github:other-org/api", "", unresolved},
		{"other org, qualified name", "security-alert:github:other-org/api", "other-org/api", unresolved},
		{"other org, short name", "security-alert:github:other-org/api", "api", unresolved},
		{"bare other-org slug id", "other-org/api", "api", unresolved},
		{"qualified name only, other org", "", "other-org/api", unresolved},
		{"id slug and name disagree on org", "security-alert:github:other-org/api", "example-org/api", unresolved},
		{"same org slug", "security-alert:github:example-org/api", "api", resolved("repository:r_api00001")},
		{"qualified name only, same org", "", "Example-Org/API", resolved("repository:r_api00001")},
		{"short name, no org qualifier", "", "api", resolved("repository:r_api00001")},
		{"unqualified provider id", "security-alert:github:api", "", resolved("repository:r_api00001")},
		{"qualified alert, slugless catalog entry", "security-alert:github:other-org/legacy", "legacy", resolved("repository:r_leg00001")},
		{"bare canonical prefix is not canonical", "repository:", "", unresolved},
	} {
		resolver := newSecurityAlertGraphRepositoryResolver(catalog)
		if got := resolver.resolve(tc.repoID, tc.repoName); got != tc.want {
			t.Errorf("%s: resolve(%q, %q) = %#v, want %#v", tc.name, tc.repoID, tc.repoName, got, tc.want)
		}
	}
}

// TestSecurityAlertGraphCrossOrgAlertOwnsNoFlagsRepository proves end to end
// through the graph builder that other-org/api's alert, with each
// repository_name shape, owns no FLAGS_REPOSITORY edge to example-org/api.
func TestSecurityAlertGraphCrossOrgAlertOwnsNoFlagsRepository(t *testing.T) {
	t.Parallel()

	const scopeID, genID = "security-alert://github/other-org", "gen-1"
	resolver := newSecurityAlertGraphRepositoryResolver([]facts.Envelope{
		slugRepositoryFact("repository:r_api00001", "api", "example-org/api"),
	})
	for i, name := range []string{"", "other-org/api", "api"} {
		alert := facts.Envelope{
			FactID: "code-" + name, ScopeID: scopeID, GenerationID: genID, FactKind: facts.SecurityAlertCodeScanningAlertFactKind,
			FencingToken: int64(i + 1),
			Payload: map[string]any{
				"repository_id": "security-alert:github:other-org/api", "repository_name": name,
				"rule_id": "js/xss", "provider": "github", "provider_alert_id": "9",
			},
		}
		write, stats := graphmodel.BuildSecurityAlertGraph(graphmodel.SecurityAlertInput{
			ScopeID: scopeID, GenerationID: genID, Envelopes: []facts.Envelope{alert},
			ResolveRepository: resolver.resolve,
		})
		if len(write.Nodes) != 1 {
			t.Fatalf("repository_name=%q: nodes = %d, want 1", name, len(write.Nodes))
		}
		for _, edge := range write.Nodes[0].Edges {
			if edge.Type == graphmodel.RelFlagsRepository {
				t.Fatalf("repository_name=%q: FLAGS_REPOSITORY -> %s, want none", name, edge.TargetKey)
			}
		}
		if stats.UnresolvedSkipped != 1 {
			t.Fatalf("repository_name=%q: stats = %#v, want the alert counted unresolved", name, stats)
		}
	}
}

// TestCanonicalRepositoryID proves only a repository: id with a non-empty
// suffix is canonical.
func TestCanonicalRepositoryID(t *testing.T) {
	t.Parallel()

	for in, want := range map[string]bool{
		"repository:r_0a1b2c3d": true, " repository:r1 ": true,
		"repository:": false, " repository: ": false, "": false,
		"security-alert:github:example-org/api": false,
	} {
		if got := canonicalRepositoryID(in); got != want {
			t.Errorf("canonicalRepositoryID(%q) = %v, want %v", in, got, want)
		}
	}
}
