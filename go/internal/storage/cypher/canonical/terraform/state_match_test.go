// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package terraform

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
)

type stubTerraformStateOwnershipResolver struct {
	calls   []struct{ kind, hash string }
	answers map[string]struct {
		repoID  string
		outcome canonical.TerraformStateOwnershipOutcome
	}
}

func (s *stubTerraformStateOwnershipResolver) ResolveOwningRepoID(
	_ context.Context,
	backendKind string,
	locatorHash string,
) (string, canonical.TerraformStateOwnershipOutcome) {
	s.calls = append(s.calls, struct{ kind, hash string }{kind: backendKind, hash: locatorHash})
	ans := s.answers[backendKind+":"+locatorHash]
	return ans.repoID, ans.outcome
}

func TestResolveTerraformStateOwnershipUsesScopeLocatorHash(t *testing.T) {
	t.Parallel()

	resolver := &stubTerraformStateOwnershipResolver{
		answers: map[string]struct {
			repoID  string
			outcome canonical.TerraformStateOwnershipOutcome
		}{
			"s3:scope-hash-v0": {
				repoID:  "repo-infra",
				outcome: canonical.TerraformStateOwnershipResolved,
			},
			"s3:fallback-hash": {
				repoID:  "repo-legacy",
				outcome: canonical.TerraformStateOwnershipResolved,
			},
		},
	}

	rows := []canonical.TerraformStateResourceRow{
		{
			UID:              "uid-1",
			BackendKind:      "s3",
			ScopeLocatorHash: "scope-hash-v0",
			LocatorHash:      "versioned-hash-v1",
		},
		{
			UID:              "uid-2",
			BackendKind:      "s3",
			ScopeLocatorHash: "scope-hash-v0",
			LocatorHash:      "versioned-hash-v2",
		},
		{
			UID:              "uid-3",
			BackendKind:      "s3",
			ScopeLocatorHash: "",
			LocatorHash:      "fallback-hash",
		},
	}

	resolved := ResolveTerraformStateOwnership(context.Background(), rows, resolver)
	wantCalls := []struct{ kind, hash string }{
		{kind: "s3", hash: "scope-hash-v0"},
		{kind: "s3", hash: "fallback-hash"},
	}
	if !reflect.DeepEqual(resolver.calls, wantCalls) {
		t.Fatalf("resolver calls = %+v, want %+v", resolver.calls, wantCalls)
	}
	if resolved[0].OwningRepoID != "repo-infra" || resolved[1].OwningRepoID != "repo-infra" {
		t.Fatalf("resolved ScopeLocatorHash rows = (%q, %q), want repo-infra", resolved[0].OwningRepoID, resolved[1].OwningRepoID)
	}
	if resolved[2].OwningRepoID != "repo-legacy" {
		t.Fatalf("fallback LocatorHash row OwningRepoID = %q, want repo-legacy", resolved[2].OwningRepoID)
	}
}

type stubBackendOwnershipResolver struct {
	answers map[string]struct {
		repoID     string
		backendUID string
		outcome    canonical.TerraformStateOwnershipOutcome
	}
}

func (s *stubBackendOwnershipResolver) ResolveOwningRepoID(
	_ context.Context, backendKind, locatorHash string,
) (string, canonical.TerraformStateOwnershipOutcome) {
	ans := s.answers[backendKind+":"+locatorHash]
	return ans.repoID, ans.outcome
}

func (s *stubBackendOwnershipResolver) ResolveOwningBackend(
	_ context.Context, backendKind, locatorHash string,
) (string, string, canonical.TerraformStateOwnershipOutcome) {
	ans := s.answers[backendKind+":"+locatorHash]
	return ans.repoID, ans.backendUID, ans.outcome
}

func TestResolveTerraformStateBackendOwnershipAndMatchTarget(t *testing.T) {
	t.Parallel()

	resolver := &stubBackendOwnershipResolver{
		answers: map[string]struct {
			repoID     string
			backendUID string
			outcome    canonical.TerraformStateOwnershipOutcome
		}{
			"s3:unique-hash": {
				repoID:     "repo-mono",
				backendUID: "backend-uid-1",
				outcome:    canonical.TerraformStateOwnershipResolved,
			},
			"s3:dup-block-hash": {
				repoID:     "repo-mono",
				backendUID: "",
				outcome:    canonical.TerraformStateOwnershipResolved,
			},
		},
	}

	resolved := ResolveTerraformStateOwnership(context.Background(), []canonical.TerraformStateResourceRow{
		{UID: "u1", BackendKind: "s3", ScopeLocatorHash: "unique-hash"},
		{UID: "u2", BackendKind: "s3", ScopeLocatorHash: "dup-block-hash"},
	}, resolver)
	if resolved[0].OwningRepoID != "repo-mono" || resolved[0].OwningBackendUID != "backend-uid-1" {
		t.Fatalf("unique row = %+v, want repo-mono + backend-uid-1", resolved[0])
	}
	if resolved[1].OwningRepoID != "repo-mono" || resolved[1].OwningBackendUID != "" {
		t.Fatalf("duplicate block row = %+v, want repo-mono + blank backend UID", resolved[1])
	}

	if addr, method, ok := ResolveTerraformStateMatchTarget("aws_s3_bucket.logs"); !ok || addr != "aws_s3_bucket.logs" || method != ResolutionMethodExactAddress {
		t.Fatalf("root match = (%q, %q, %v), want (aws_s3_bucket.logs, %q, true)", addr, method, ok, ResolutionMethodExactAddress)
	}
	if addr, method, ok := ResolveTerraformStateMatchTarget(`module.net["prod"].aws_subnet.priv[key:a]`); !ok || addr != "aws_subnet.priv" || method != ResolutionMethodResolvedModuleAddress {
		t.Fatalf("module match = (%q, %q, %v), want (aws_subnet.priv, %q, true)", addr, method, ok, ResolutionMethodResolvedModuleAddress)
	}
	if addr, method, ok := ResolveTerraformStateMatchTarget("module..aws_subnet.priv"); ok || addr != "" || method != "" {
		t.Fatalf("malformed address = (%q, %q, %v), want empty/false", addr, method, ok)
	}
	if !strings.Contains(TerraformStateTracksStateEdgeRetractCypher, "WHERE s.uid IN $uids\nCALL {") {
		t.Fatalf("retract template missing anchored CALL subquery:\n%s", TerraformStateTracksStateEdgeRetractCypher)
	}
}

func TestTerraformStateMatchesConfigEdgeRetractCypherCoversModuleDeclarations(t *testing.T) {
	t.Parallel()

	if !strings.Contains(TerraformStateMatchesConfigEdgeRetractCypher, "c:TerraformResource") ||
		!strings.Contains(TerraformStateMatchesConfigEdgeRetractCypher, "c:TerraformModule") {
		t.Fatalf("TerraformStateMatchesConfigEdgeRetractCypher must retract stale MATCHES_STATE edges for both TerraformResource and TerraformModule:\n%s", TerraformStateMatchesConfigEdgeRetractCypher)
	}
}

type stubExternalModuleMatchResolver struct {
	counts     map[string]int
	extResults map[string]TerraformStateExternalModuleMatchResult
	extErr     error
	extQueries []TerraformStateExternalModuleMatchQuery
}

func (s *stubExternalModuleMatchResolver) CountConfigMatchCandidates(_ context.Context, queries []TerraformStateConfigMatchQuery) (map[string]int, error) {
	out := make(map[string]int, len(queries))
	for _, q := range queries {
		if c, ok := s.counts[q.UID]; ok {
			out[q.UID] = c
		}
	}
	return out, nil
}

func (s *stubExternalModuleMatchResolver) ResolveExternalModuleConfigMatches(_ context.Context, queries []TerraformStateExternalModuleMatchQuery) (map[string]TerraformStateExternalModuleMatchResult, error) {
	s.extQueries = append([]TerraformStateExternalModuleMatchQuery(nil), queries...)
	if s.extErr != nil {
		return nil, s.extErr
	}
	return s.extResults, nil
}

func TestResolveTerraformStateConfigMatchAmbiguityExternalModules(t *testing.T) {
	t.Parallel()

	resolver := &stubExternalModuleMatchResolver{
		counts: map[string]int{
			"uid-root":          1,
			"uid-registry":      0,
			"uid-git-indexed":   0,
			"uid-git-fallback":  0,
			"uid-deleted-mod":   0,
			"uid-ambiguous-mod": 0,
		},
		extResults: map[string]TerraformStateExternalModuleMatchResult{
			"uid-registry": {
				TargetKind:       ConfigMatchTargetModule,
				TargetUID:        "mod-uid-db-cluster",
				TargetRepoID:     "repo-stack",
				TargetAddress:    "db_cluster",
				ResolutionMethod: ResolutionMethodExternalModuleDeclaration,
			},
			"uid-git-indexed": {
				TargetKind:       ConfigMatchTargetResource,
				TargetUID:        "res-uid-ext-rds",
				TargetRepoID:     "repo-tf-rds",
				TargetAddress:    "aws_rds_cluster_instance.this",
				ResolutionMethod: ResolutionMethodExternalModuleResource,
			},
			"uid-git-fallback": {
				TargetKind:       ConfigMatchTargetModule,
				TargetUID:        "mod-uid-git-fallback",
				TargetRepoID:     "repo-stack",
				TargetAddress:    "git_unindexed",
				ResolutionMethod: ResolutionMethodExternalModuleDeclaration,
			},
			"uid-ambiguous-mod": {
				Ambiguous: true,
			},
		},
	}

	rows := []canonical.TerraformStateResourceRow{
		{UID: "uid-root", Address: "aws_vpc.main", OwningRepoID: "repo-stack"},
		{UID: "uid-registry", Address: "module.db_cluster.aws_rds_cluster_instance.this[0]", OwningRepoID: "repo-stack"},
		{UID: "uid-git-indexed", Address: "module.rds.aws_rds_cluster_instance.this[0]", OwningRepoID: "repo-stack"},
		{UID: "uid-git-fallback", Address: "module.git_unindexed.aws_s3_bucket.logs", OwningRepoID: "repo-stack"},
		{UID: "uid-deleted-mod", Address: "module.deleted_mod.aws_s3_bucket.x", OwningRepoID: "repo-stack"},
		{UID: "uid-ambiguous-mod", Address: "module.dup_mod.aws_s3_bucket.x", OwningRepoID: "repo-stack"},
	}

	resolved := ResolveTerraformStateConfigMatchAmbiguity(context.Background(), rows, resolver)
	if len(resolver.extQueries) != 5 {
		t.Fatalf("external queries = %d, want 5 (all zero-count module-prefixed rows)", len(resolver.extQueries))
	}
	if resolved[4].ConfigMatchNoCandidate != true || resolved[4].ConfigMatchAmbiguous != false {
		t.Fatalf("deleted_mod flags = (noCand=%v, amb=%v), want (true, false)", resolved[4].ConfigMatchNoCandidate, resolved[4].ConfigMatchAmbiguous)
	}
	if resolved[5].ConfigMatchAmbiguous != true {
		t.Fatalf("ambiguous_mod ConfigMatchAmbiguous = false, want true")
	}

	parts := TerraformStateMatchesConfigEdgeParts(canonical.CanonicalMaterialization{
		ScopeID:                 "state_snapshot:s3:hash-1",
		GenerationID:            "gen-1",
		TerraformStateResources: resolved,
	}, 500)
	if len(parts) != 3 {
		t.Fatalf("edge parts = %d, want 3 (same-repo resource, cross-repo resource by uid, owning module declaration)", len(parts))
	}

	emittedByUID := map[string]struct {
		cypher string
		row    map[string]any
	}{}
	for _, part := range parts {
		for _, r := range part.Parameters["rows"].([]map[string]any) {
			emittedByUID[r["uid"].(string)] = struct {
				cypher string
				row    map[string]any
			}{cypher: part.Cypher, row: r}
		}
	}
	if len(emittedByUID) != 4 {
		t.Fatalf("emitted MATCHES_STATE rows = %d, want 4: %#v", len(emittedByUID), emittedByUID)
	}
	if got := emittedByUID["uid-registry"]; got.cypher != TerraformStateMatchesModuleEdgeCypher ||
		got.row["target_uid"] != "mod-uid-db-cluster" ||
		got.row["resolution_method"] != ResolutionMethodExternalModuleDeclaration {
		t.Fatalf("uid-registry edge = %#v, want TerraformModule mod-uid-db-cluster", got)
	}
	if got := emittedByUID["uid-git-indexed"]; got.cypher != TerraformStateMatchesResourceByUIDEdgeCypher ||
		got.row["target_uid"] != "res-uid-ext-rds" ||
		got.row["resolution_method"] != ResolutionMethodExternalModuleResource {
		t.Fatalf("uid-git-indexed edge = %#v, want TerraformResource res-uid-ext-rds", got)
	}
	if got := emittedByUID["uid-git-fallback"]; got.cypher != TerraformStateMatchesModuleEdgeCypher ||
		got.row["target_uid"] != "mod-uid-git-fallback" {
		t.Fatalf("uid-git-fallback edge = %#v, want TerraformModule mod-uid-git-fallback", got)
	}
	if _, leaked := emittedByUID["uid-deleted-mod"]; leaked {
		t.Fatal("deleted_mod unexpectedly emitted MATCHES_STATE edge")
	}
	if _, leaked := emittedByUID["uid-ambiguous-mod"]; leaked {
		t.Fatal("ambiguous_mod unexpectedly emitted MATCHES_STATE edge")
	}

	// Resolver error fails closed on all external module queries.
	errResolver := &stubExternalModuleMatchResolver{
		counts: map[string]int{"uid-registry": 0},
		extErr: errors.New("neo4j unavailable"),
	}
	errOut := ResolveTerraformStateConfigMatchAmbiguity(context.Background(), rows[1:2], errResolver)
	if !errOut[0].ConfigMatchAmbiguous {
		t.Fatal("external resolver error did not fail closed with ConfigMatchAmbiguous=true")
	}
}

func TestReduceExternalModuleMatchCandidatesAndExtractModuleCallNames(t *testing.T) {
	t.Parallel()

	names, modAddr, ok := ExtractModuleCallNames(`module.platform["prod.us"].module.db_cluster[0].aws_rds_cluster_instance.this[0]`)
	if !ok || modAddr != "module.platform.module.db_cluster" || !reflect.DeepEqual(names, []string{"db_cluster", "platform"}) {
		t.Fatalf("ExtractModuleCallNames() = (%v, %q, %v), want ([db_cluster platform], module.platform.module.db_cluster, true)", names, modAddr, ok)
	}
	if _, _, ok := ExtractModuleCallNames("aws_vpc.main"); ok {
		t.Fatal("ExtractModuleCallNames() returned ok=true for root resource")
	}
	if _, _, ok := ExtractModuleCallNames("module..aws_vpc.bad"); ok {
		t.Fatal("ExtractModuleCallNames() returned ok=true for malformed address")
	}

	isExternal := func(_ string, src string) bool {
		return !strings.HasPrefix(src, "./")
	}
	queries := []TerraformStateExternalModuleMatchQuery{
		{UID: "u-reg", OwningRepoID: "repo-stack", ModuleAddress: "module.db_cluster", ModuleNames: []string{"db_cluster"}, ResourceName: "aws_rds_cluster_instance.this"},
		{UID: "u-git-res", OwningRepoID: "repo-stack", ModuleAddress: "module.rds", ModuleNames: []string{"rds"}, ResourceName: "aws_rds_cluster_instance.this"},
		{UID: "u-git-amb", OwningRepoID: "repo-stack", ModuleAddress: "module.rds", ModuleNames: []string{"rds"}, ResourceName: "aws_s3_bucket.shared"},
		{UID: "u-local-del", OwningRepoID: "repo-stack", ModuleAddress: "module.local_mod", ModuleNames: []string{"local_mod"}, ResourceName: "aws_s3_bucket.deleted"},
		{UID: "u-mod-amb", OwningRepoID: "repo-stack", ModuleAddress: "module.dup", ModuleNames: []string{"dup"}, ResourceName: "aws_s3_bucket.x"},
	}
	resCands := []ExternalModuleResourceCandidate{
		{UID: "u-git-res", TargetUID: "res-1", TargetRepoID: "repo-tf-rds"},
		{UID: "u-git-amb", TargetUID: "res-a", TargetRepoID: "repo-mod-a"},
		{UID: "u-git-amb", TargetUID: "res-b", TargetRepoID: "repo-mod-b"},
	}
	modCands := []ExternalModuleDeclarationCandidate{
		{UID: "u-reg", Depth: 0, ModuleName: "db_cluster", TargetUID: "mod-db", ModuleSource: "registry.example/org/rds-cluster/aws", ModulePath: "main.tf"},
		{UID: "u-git-amb", Depth: 0, ModuleName: "rds", TargetUID: "mod-rds", ModuleSource: "git::https://github.com/org/tf-rds.git", ModulePath: "main.tf"},
		{UID: "u-local-del", Depth: 0, ModuleName: "local_mod", TargetUID: "mod-local", ModuleSource: "./modules/local", ModulePath: "main.tf"},
		{UID: "u-mod-amb", Depth: 0, ModuleName: "dup", TargetUID: "mod-dup-1", ModuleSource: "registry.example/org/a/aws", ModulePath: "a/main.tf"},
		{UID: "u-mod-amb", Depth: 0, ModuleName: "dup", TargetUID: "mod-dup-2", ModuleSource: "registry.example/org/b/aws", ModulePath: "b/main.tf"},
	}

	got := ReduceExternalModuleMatchCandidates(queries, resCands, modCands, isExternal)
	if got["u-reg"].TargetKind != ConfigMatchTargetModule || got["u-reg"].TargetUID != "mod-db" {
		t.Fatalf("u-reg = %+v, want module mod-db", got["u-reg"])
	}
	if got["u-git-res"].TargetKind != ConfigMatchTargetResource || got["u-git-res"].TargetUID != "res-1" {
		t.Fatalf("u-git-res = %+v, want resource res-1", got["u-git-res"])
	}
	if !got["u-git-amb"].Ambiguous {
		t.Fatalf("u-git-amb = %+v, want Ambiguous=true (must not fall back to module when cross-repo resource is ambiguous)", got["u-git-amb"])
	}
	if _, exists := got["u-local-del"]; exists {
		t.Fatalf("u-local-del = %+v, want absent (local module must not match)", got["u-local-del"])
	}
	if !got["u-mod-amb"].Ambiguous {
		t.Fatalf("u-mod-amb = %+v, want Ambiguous=true", got["u-mod-amb"])
	}
}
