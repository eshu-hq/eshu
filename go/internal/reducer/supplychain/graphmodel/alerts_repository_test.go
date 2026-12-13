// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

const providerRepoID = "security-alert:github:example-org/api"

func providerScopedAlert(kind, alertID string, extra map[string]any) facts.Envelope {
	payload := map[string]any{
		"provider": "github", "repository_id": providerRepoID, "repository_name": "api",
		"provider_alert_id": alertID,
	}
	for k, v := range extra {
		payload[k] = v
	}
	return ownFact(kind, kind+"-"+alertID, 1, payload)
}

// stubResolver resolves by a fixed table and records every lookup.
type stubResolver struct {
	table map[string]RepositoryResolution
	calls []string
}

func (r *stubResolver) resolve(repositoryID, repositoryName string) RepositoryResolution {
	r.calls = append(r.calls, repositoryID+"|"+repositoryName)
	if res, ok := r.table[repositoryID]; ok {
		return res
	}
	return RepositoryResolution{Outcome: RepositoryUnresolved}
}

func flagsRepositoryTargets(node Node) []string {
	var out []string
	for _, e := range node.Edges {
		if e.Type == RelFlagsRepository {
			out = append(out, e.TargetKey)
		}
	}
	return out
}

// TestBuildSecurityAlertGraphResolvesProviderRepositoryToCanonical proves an
// alert whose repository_id is provider-scoped
// (security-alert:github:<org>/<repo>) carries the canonical
// repository:r_<hex> id on both SecurityAlert.repository_id and the
// FLAGS_REPOSITORY anchor, for all three alert kinds. The node identity stays
// on the provider id, so a tombstone deletes the node the live fact wrote
// whatever the resolver later says, and the provider id is kept as metadata.
func TestBuildSecurityAlertGraphResolvesProviderRepositoryToCanonical(t *testing.T) {
	resolver := &stubResolver{table: map[string]RepositoryResolution{
		providerRepoID: {RepositoryID: "repository:r_0a1b2c3d", Outcome: RepositoryResolved},
	}}
	write, stats := BuildSecurityAlertGraph(SecurityAlertInput{
		ScopeID: testScope, GenerationID: testGen, ResolveRepository: resolver.resolve,
		Envelopes: []facts.Envelope{
			providerScopedAlert(facts.SecurityAlertRepositoryAlertFactKind, "1", nil),
			providerScopedAlert(facts.SecurityAlertCodeScanningAlertFactKind, "2", map[string]any{"rule_id": "js/xss"}),
			providerScopedAlert(facts.SecurityAlertSecretScanningAlertFactKind, "3", map[string]any{"secret_type": "github_pat"}),
		},
	})
	if len(write.Nodes) != 3 {
		t.Fatalf("nodes = %d, want 3", len(write.Nodes))
	}
	for _, node := range write.Nodes {
		if got := node.Properties["repository_id"]; got != "repository:r_0a1b2c3d" {
			t.Fatalf("%s repository_id = %v, want the canonical id", node.ID, got)
		}
		if got := node.Properties["provider_repository_id"]; got != providerRepoID {
			t.Fatalf("%s provider_repository_id = %v", node.ID, got)
		}
		if got := flagsRepositoryTargets(node); len(got) != 1 || got[0] != "repository:r_0a1b2c3d" {
			t.Fatalf("%s FLAGS_REPOSITORY targets = %v", node.ID, got)
		}
	}
	ids := map[string]bool{}
	for _, node := range write.Nodes {
		ids[node.ID] = true
	}
	for kind, key := range map[string]string{AlertKindDependency: "1", AlertKindCodeScanning: "2", AlertKindSecretScanning: "3"} {
		if want := SecurityAlertNodeID(kind, "github", providerRepoID, key); !ids[want] {
			t.Fatalf("node ids %v must stay on the provider repository id, missing %s", ids, want)
		}
	}
	if len(resolver.calls) != 3 || resolver.calls[0] != providerRepoID+"|api" {
		t.Fatalf("resolver calls = %v, want one per alert carrying the repository name", resolver.calls)
	}
	if stats.UnresolvedSkipped != 0 || stats.AmbiguousSkipped != 0 {
		t.Fatalf("stats = %#v", stats)
	}
}

// TestBuildSecurityAlertGraphUnresolvedAndAmbiguousRepositoriesFailClosed
// proves an alert whose provider repository resolves to no canonical
// repository, or to more than one, still gets its node (keyed and labelled
// by the provider id) but owns no FLAGS_REPOSITORY edge: the anchor is never
// guessed, and each case is counted.
func TestBuildSecurityAlertGraphUnresolvedAndAmbiguousRepositoriesFailClosed(t *testing.T) {
	for name, tc := range map[string]struct {
		res                   RepositoryResolution
		unresolved, ambiguous int
	}{
		"unmatched": {RepositoryResolution{Outcome: RepositoryUnresolved}, 1, 0},
		"ambiguous": {RepositoryResolution{Outcome: RepositoryAmbiguous}, 0, 1},
		// An ambiguous outcome never anchors, even when the resolver also
		// names an id; a resolved outcome with a blank id is unresolved.
		"ambiguous naming an id": {RepositoryResolution{RepositoryID: "repository:r_0a1b2c3d", Outcome: RepositoryAmbiguous}, 0, 1},
		"resolved with blank id": {RepositoryResolution{RepositoryID: "  ", Outcome: RepositoryResolved}, 1, 0},
	} {
		t.Run(name, func(t *testing.T) {
			resolver := &stubResolver{table: map[string]RepositoryResolution{providerRepoID: tc.res}}
			write, stats := BuildSecurityAlertGraph(SecurityAlertInput{
				ScopeID: testScope, GenerationID: testGen, ResolveRepository: resolver.resolve,
				Envelopes: []facts.Envelope{providerScopedAlert(facts.SecurityAlertRepositoryAlertFactKind, "1", map[string]any{"cve_id": "CVE-2026-0001"})},
			})
			if len(write.Nodes) != 1 {
				t.Fatalf("nodes = %d, want 1", len(write.Nodes))
			}
			node := write.Nodes[0]
			if got := flagsRepositoryTargets(node); len(got) != 0 {
				t.Fatalf("FLAGS_REPOSITORY = %v, want none", got)
			}
			if node.Properties["repository_id"] != providerRepoID || node.Properties["provider_repository_id"] != providerRepoID {
				t.Fatalf("props = %#v, want the provider id kept, not a guess", node.Properties)
			}
			if len(node.Edges) != 1 || node.Edges[0].Type != RelReferencesAdvisory {
				t.Fatalf("edges = %#v, want only the advisory edge", node.Edges)
			}
			if stats.UnresolvedSkipped != tc.unresolved || stats.AmbiguousSkipped != tc.ambiguous {
				t.Fatalf("stats = %#v", stats)
			}
		})
	}
}

// TestBuildSecurityAlertGraphWithoutResolverKeepsRepositoryID proves a nil
// resolver keeps the decoded repository_id as the anchor, unchanged.
func TestBuildSecurityAlertGraphWithoutResolverKeepsRepositoryID(t *testing.T) {
	write, _ := BuildSecurityAlertGraph(SecurityAlertInput{
		ScopeID: testScope, GenerationID: testGen,
		Envelopes: []facts.Envelope{dependencyAlertFact("7", 1)},
	})
	if got := flagsRepositoryTargets(write.Nodes[0]); len(got) != 1 || got[0] != "repository:r1" {
		t.Fatalf("FLAGS_REPOSITORY = %v", got)
	}
}

// TestBuildSecurityAlertGraphSameFenceRepositoryConflictKeepsProviderID
// proves two facts for one alert at the same fence that resolve to different
// canonical repositories own no FLAGS_REPOSITORY edge and keep the provider
// repository id on SecurityAlert.repository_id, never the first fact's
// canonical id.
func TestBuildSecurityAlertGraphSameFenceRepositoryConflictKeepsProviderID(t *testing.T) {
	byName := map[string]string{"api": "repository:r_0a1b2c3d", "api-fork": "repository:r_9f8e7d6c"}
	resolve := func(_, repositoryName string) RepositoryResolution {
		return RepositoryResolution{RepositoryID: byName[repositoryName], Outcome: RepositoryResolved}
	}
	first := providerScopedAlert(facts.SecurityAlertRepositoryAlertFactKind, "1", nil)
	second := providerScopedAlert(facts.SecurityAlertRepositoryAlertFactKind, "1", map[string]any{"repository_name": "api-fork"})
	second.FactID = "second"
	write, stats := BuildSecurityAlertGraph(SecurityAlertInput{
		ScopeID: testScope, GenerationID: testGen, ResolveRepository: resolve,
		Envelopes: []facts.Envelope{first, second},
	})
	if len(write.Nodes) != 1 {
		t.Fatalf("nodes = %d, want 1", len(write.Nodes))
	}
	node := write.Nodes[0]
	if got := flagsRepositoryTargets(node); len(got) != 0 {
		t.Fatalf("FLAGS_REPOSITORY = %v, want none on a same-fence conflict", got)
	}
	if got := node.Properties["repository_id"]; got != providerRepoID {
		t.Fatalf("repository_id = %v, want the provider id %q on a conflict", got, providerRepoID)
	}
	if stats.AmbiguousSkipped != 1 {
		t.Fatalf("stats = %#v, want the conflict counted once", stats)
	}
}

// TestBuildSecurityAlertGraphCountsEachAlertSkipOnce proves the repository
// resolution skip is recorded once per alert node, after the newest fence
// wins and same-fence conflicts are found: never once per envelope. An
// outranked older fact and a winning tombstone count nothing; same-fence facts
// whose resolutions disagree count one ambiguous skip and no unresolved skip.
func TestBuildSecurityAlertGraphCountsEachAlertSkipOnce(t *testing.T) {
	resolve := func(_, repositoryName string) RepositoryResolution {
		switch repositoryName {
		case "api":
			return RepositoryResolution{RepositoryID: "repository:r_1", Outcome: RepositoryResolved}
		case "api-fork":
			return RepositoryResolution{RepositoryID: "repository:r_2", Outcome: RepositoryResolved}
		case "amb":
			return RepositoryResolution{Outcome: RepositoryAmbiguous}
		}
		return RepositoryResolution{Outcome: RepositoryUnresolved}
	}
	type fact struct {
		name      string
		token     int64
		tombstone bool
	}
	for name, tc := range map[string]struct {
		facts                 []fact
		unresolved, ambiguous int
		flags                 []string
		deleted               bool
	}{
		"single unresolved":              {facts: []fact{{"unk", 1, false}}, unresolved: 1},
		"single ambiguous":               {facts: []fact{{"amb", 1, false}}, ambiguous: 1},
		"resolved then unresolved":       {facts: []fact{{"api", 1, false}, {"unk", 1, false}}, ambiguous: 1},
		"unresolved then resolved":       {facts: []fact{{"unk", 1, false}, {"api", 1, false}}, ambiguous: 1},
		"two unresolved":                 {facts: []fact{{"unk", 1, false}, {"unk", 1, false}}, unresolved: 1},
		"two ambiguous":                  {facts: []fact{{"amb", 1, false}, {"amb", 1, false}}, ambiguous: 1},
		"unresolved then ambiguous":      {facts: []fact{{"unk", 1, false}, {"amb", 1, false}}, ambiguous: 1},
		"ambiguous then unresolved":      {facts: []fact{{"amb", 1, false}, {"unk", 1, false}}, ambiguous: 1},
		"two resolved repositories":      {facts: []fact{{"api", 1, false}, {"api-fork", 1, false}}, ambiguous: 1},
		"older unresolved outranked":     {facts: []fact{{"unk", 1, false}, {"api", 2, false}}, flags: []string{"repository:r_1"}},
		"newer unresolved wins":          {facts: []fact{{"api", 1, false}, {"unk", 2, false}}, unresolved: 1},
		"older ambiguous outranked":      {facts: []fact{{"api", 2, false}, {"amb", 1, false}}, flags: []string{"repository:r_1"}},
		"same-fence tombstone wins":      {facts: []fact{{"unk", 1, false}, {"unk", 1, true}}, deleted: true},
		"tombstone then same-fence live": {facts: []fact{{"unk", 1, true}, {"unk", 1, false}}, deleted: true},
		"newer tombstone wins":           {facts: []fact{{"amb", 1, false}, {"unk", 2, true}}, deleted: true},
	} {
		t.Run(name, func(t *testing.T) {
			var envelopes []facts.Envelope
			for i, f := range tc.facts {
				env := providerScopedAlert(facts.SecurityAlertRepositoryAlertFactKind, "1", map[string]any{"repository_name": f.name})
				env.FactID = env.FactID + "-" + string(rune('a'+i))
				env.FencingToken = f.token
				env.IsTombstone = f.tombstone
				envelopes = append(envelopes, env)
			}
			write, stats := BuildSecurityAlertGraph(SecurityAlertInput{
				ScopeID: testScope, GenerationID: testGen, ResolveRepository: resolve, Envelopes: envelopes,
			})
			if stats.UnresolvedSkipped != tc.unresolved || stats.AmbiguousSkipped != tc.ambiguous {
				t.Fatalf("stats = %#v, want unresolved=%d ambiguous=%d", stats, tc.unresolved, tc.ambiguous)
			}
			if tc.deleted {
				if len(write.Nodes) != 0 || len(write.Deletions) != 1 {
					t.Fatalf("write = %#v, want only the deletion", write)
				}
				return
			}
			if len(write.Nodes) != 1 || len(write.Deletions) != 0 {
				t.Fatalf("write = %#v, want one node", write)
			}
			if got := flagsRepositoryTargets(write.Nodes[0]); len(got) != len(tc.flags) || (len(got) == 1 && got[0] != tc.flags[0]) {
				t.Fatalf("FLAGS_REPOSITORY = %v, want %v", got, tc.flags)
			}
		})
	}
}
