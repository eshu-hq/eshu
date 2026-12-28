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

	matcher := testExternalModuleSourceMatcher()
	queries := []TerraformStateExternalModuleMatchQuery{
		{UID: "u-reg", OwningRepoID: "repo-stack", ModuleAddress: "module.db_cluster", ModuleNames: []string{"db_cluster"}, ResourceName: "aws_rds_cluster_instance.this"},
		{UID: "u-git-res", OwningRepoID: "repo-stack", ModuleAddress: "module.rds", ModuleNames: []string{"rds"}, ResourceName: "aws_rds_cluster_instance.this"},
		{UID: "u-git-amb", OwningRepoID: "repo-stack", ModuleAddress: "module.rds", ModuleNames: []string{"rds"}, ResourceName: "aws_s3_bucket.shared"},
		{UID: "u-local-del", OwningRepoID: "repo-stack", ModuleAddress: "module.local_mod", ModuleNames: []string{"local_mod"}, ResourceName: "aws_s3_bucket.deleted"},
		{UID: "u-mod-amb", OwningRepoID: "repo-stack", ModuleAddress: "module.dup", ModuleNames: []string{"dup"}, ResourceName: "aws_s3_bucket.x"},
	}
	resCands := []ExternalModuleResourceCandidate{
		{
			OwningRepoID:               "repo-stack",
			Address:                    "aws_rds_cluster_instance.this",
			TargetUID:                  "res-1",
			TargetRepoID:               "repo-tf-rds",
			TargetRelativePath:         "modules/cluster/main.tf",
			TargetRepoNormalizedRemote: "https://github.com/org/tf-rds",
		},
		{
			OwningRepoID:               "repo-stack",
			Address:                    "aws_rds_cluster_instance.this",
			TargetUID:                  "res-other-subdir",
			TargetRepoID:               "repo-tf-rds",
			TargetRelativePath:         "modules/other/main.tf",
			TargetRepoNormalizedRemote: "https://github.com/org/tf-rds",
		},
		{
			OwningRepoID:               "repo-stack",
			Address:                    "aws_rds_cluster_instance.this",
			TargetUID:                  "res-unrelated-repo",
			TargetRepoID:               "repo-tf-vpc",
			TargetRelativePath:         "modules/cluster/main.tf",
			TargetRepoNormalizedRemote: "https://github.com/org/tf-vpc",
		},
		{
			OwningRepoID:               "repo-stack",
			Address:                    "aws_s3_bucket.shared",
			TargetUID:                  "res-a",
			TargetRepoID:               "repo-tf-rds",
			TargetRelativePath:         "modules/cluster/a.tf",
			TargetRepoNormalizedRemote: "https://github.com/org/tf-rds",
		},
		{
			OwningRepoID:               "repo-stack",
			Address:                    "aws_s3_bucket.shared",
			TargetUID:                  "res-b",
			TargetRepoID:               "repo-tf-rds",
			TargetRelativePath:         "modules/cluster/b.tf",
			TargetRepoNormalizedRemote: "https://github.com/org/tf-rds",
		},
	}
	modCands := []ExternalModuleDeclarationCandidate{
		{OwningRepoID: "repo-stack", ModuleName: "db_cluster", TargetUID: "mod-db", ModuleSource: "registry.example/org/rds-cluster/aws", ModulePath: "main.tf"},
		{OwningRepoID: "repo-stack", ModuleName: "rds", TargetUID: "mod-rds", ModuleSource: "git::https://github.com/org/tf-rds.git//modules/cluster?ref=v1.0", ModulePath: "main.tf"},
		{OwningRepoID: "repo-stack", ModuleName: "local_mod", TargetUID: "mod-local", ModuleSource: "./modules/local", ModulePath: "main.tf"},
		{OwningRepoID: "repo-stack", ModuleName: "dup", TargetUID: "mod-dup-1", ModuleSource: "registry.example/org/a/aws", ModulePath: "a/main.tf"},
		{OwningRepoID: "repo-stack", ModuleName: "dup", TargetUID: "mod-dup-2", ModuleSource: "registry.example/org/b/aws", ModulePath: "b/main.tf"},
	}

	got := reduceExternalModuleMatchCandidates(queries, resCands, modCands, matcher)
	if got["u-reg"].TargetKind != ConfigMatchTargetModule || got["u-reg"].TargetUID != "mod-db" {
		t.Fatalf("u-reg = %+v, want module mod-db", got["u-reg"])
	}
	if got["u-git-res"].TargetKind != ConfigMatchTargetResource || got["u-git-res"].TargetUID != "res-1" {
		t.Fatalf("u-git-res = %+v, want resource res-1 (matching repo URL + //modules/cluster subdir only)", got["u-git-res"])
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

func testExternalModuleSourceMatcher() ExternalModuleSourceMatcher {
	normalize := func(raw string) string {
		s := strings.TrimSpace(raw)
		s, _, _ = strings.Cut(s, "?")
		for _, p := range []string{"git::", "https://", "http://", "ssh://"} {
			s = strings.TrimPrefix(s, p)
		}
		s = strings.TrimSuffix(strings.ToLower(strings.TrimRight(s, "/")), ".git")
		return s
	}
	parseGit := func(src string) (string, string, bool) {
		if !strings.HasPrefix(src, "git::") && !strings.HasPrefix(src, "https://github.com/") {
			return "", "", false
		}
		s := strings.TrimPrefix(strings.TrimSpace(src), "git::")
		s, _, _ = strings.Cut(s, "?")
		start := 0
		if idx := strings.Index(s, "://"); idx >= 0 {
			start = idx + 3
		}
		subdir := ""
		if subIdx := strings.Index(s[start:], "//"); subIdx >= 0 {
			subdir = strings.Trim(s[start+subIdx+2:], "/")
			s = s[:start+subIdx]
		}
		return normalize(s), subdir, true
	}
	return ExternalModuleSourceMatcher{
		IsExternalSource: func(filePath, src string) bool {
			if strings.HasPrefix(src, "./") {
				return false
			}
			if strings.HasPrefix(src, "../") {
				_, _, isCrossRepo := parseCrossRepoLocalTarget(filePath, src)
				return isCrossRepo
			}
			return true
		},
		ParseGitSource:  parseGit,
		NormalizeGitURL: normalize,
	}
}

func TestTerraformStateExternalModuleDeclarationCypherPrefersRelativePath(t *testing.T) {
	t.Parallel()

	if !strings.Contains(TerraformStateExternalModuleDeclarationCandidatesCypher, "COALESCE(m.relative_path, m.path) AS module_path") {
		t.Fatalf("TerraformStateExternalModuleDeclarationCandidatesCypher must prefer m.relative_path over repo-qualified m.path:\n%s", TerraformStateExternalModuleDeclarationCandidatesCypher)
	}
	// Realistic canonical node properties: m.relative_path = "main.tf" (whereas
	// m.path = "/repos/stack-infra/main.tf" would mask "../shared-infra/modules/rds").
	matcher := testExternalModuleSourceMatcher()
	queries := []TerraformStateExternalModuleMatchQuery{
		{UID: "u-cross-rel", OwningRepoID: "repo-stack", ModuleAddress: "module.shared_rds", ModuleNames: []string{"shared_rds"}, ResourceName: "aws_rds_cluster.main"},
	}
	modCands := []ExternalModuleDeclarationCandidate{
		{OwningRepoID: "repo-stack", ModuleName: "shared_rds", TargetUID: "mod-shared-rds", ModuleSource: "../shared-infra/modules/rds", ModulePath: "main.tf"},
	}
	resCands := []ExternalModuleResourceCandidate{
		{
			OwningRepoID:       "repo-stack",
			Address:            "aws_rds_cluster.main",
			TargetUID:          "res-shared-rds",
			TargetRepoID:       "repo-shared-infra",
			TargetRelativePath: "modules/rds/main.tf",
			TargetRepoName:     "shared-infra",
		},
	}
	got := reduceExternalModuleMatchCandidates(queries, resCands, modCands, matcher)
	if got["u-cross-rel"].TargetKind != ConfigMatchTargetResource || got["u-cross-rel"].TargetUID != "res-shared-rds" {
		t.Fatalf("cross_repo_local with relative_path = %+v, want TerraformResource res-shared-rds", got["u-cross-rel"])
	}
}

func TestReduceExternalModuleMatchCandidatesFailsClosedOnRemovedLocalAndUnrelatedUsesModule(t *testing.T) {
	t.Parallel()

	matcher := testExternalModuleSourceMatcher()
	queries := []TerraformStateExternalModuleMatchQuery{
		// F1a: removed module call while owner has unrelated USES_MODULE -> repo-shared-logging
		{UID: "u-f1a-removed", OwningRepoID: "repo-owner", ModuleAddress: "module.deleted_mod", ModuleNames: []string{"deleted_mod"}, ResourceName: "aws_s3_bucket.this"},
		// F1b: deleted resource in local module while owner has unrelated USES_MODULE
		{UID: "u-f1b-local-del", OwningRepoID: "repo-owner", ModuleAddress: "module.local_mod", ModuleNames: []string{"local_mod"}, ResourceName: "aws_s3_bucket.this"},
		// F1c: opaque external registry module while owner has unrelated USES_MODULE -> tf-vpc
		{UID: "u-f1c-registry", OwningRepoID: "repo-owner", ModuleAddress: "module.db_cluster", ModuleNames: []string{"db_cluster"}, ResourceName: "aws_security_group.this"},
		// F6b: mixed local + external module "vpc" in monorepo
		{UID: "u-f6b-mixed", OwningRepoID: "repo-owner", ModuleAddress: "module.vpc", ModuleNames: []string{"vpc"}, ResourceName: "aws_subnet.priv"},
	}
	resCands := []ExternalModuleResourceCandidate{
		{OwningRepoID: "repo-owner", Address: "aws_s3_bucket.this", TargetUID: "res-shared-logging-bucket", TargetRepoID: "repo-shared-logging", TargetRepoNormalizedRemote: "https://github.com/org/shared-logging"},
		{OwningRepoID: "repo-owner", Address: "aws_security_group.this", TargetUID: "res-tf-vpc-sg", TargetRepoID: "repo-tf-vpc", TargetRepoNormalizedRemote: "https://github.com/org/tf-vpc"},
		{OwningRepoID: "repo-owner", Address: "aws_subnet.priv", TargetUID: "res-tf-vpc-subnet", TargetRepoID: "repo-tf-vpc", TargetRepoNormalizedRemote: "https://github.com/org/tf-vpc"},
	}
	modCands := []ExternalModuleDeclarationCandidate{
		{OwningRepoID: "repo-owner", ModuleName: "local_mod", TargetUID: "mod-local", ModuleSource: "./modules/local", ModulePath: "main.tf"},
		{OwningRepoID: "repo-owner", ModuleName: "db_cluster", TargetUID: "mod-db-cluster", ModuleSource: "registry.example/org/rds/aws", ModulePath: "main.tf"},
		{OwningRepoID: "repo-owner", ModuleName: "vpc", TargetUID: "mod-vpc-local", ModuleSource: "./modules/vpc", ModulePath: "envs/dev/main.tf"},
		{OwningRepoID: "repo-owner", ModuleName: "vpc", TargetUID: "mod-vpc-ext", ModuleSource: "terraform-aws-modules/vpc/aws", ModulePath: "envs/prod/main.tf"},
	}

	plan := PlanExternalModuleMatchResolution(queries, modCands, matcher)
	if len(plan.ResourceLookupRows()) != 0 {
		t.Fatalf("ResourceLookupRows() = %+v, want 0 (removed, local, registry, and ambiguous modules must NEVER query USES_MODULE)", plan.ResourceLookupRows())
	}

	got := CompleteExternalModuleMatchResolution(queries, plan, resCands, matcher)
	if res, exists := got["u-f1a-removed"]; exists {
		t.Fatalf("F1a removed module falsely matched %+v, want absent", res)
	}
	if res, exists := got["u-f1b-local-del"]; exists {
		t.Fatalf("F1b deleted local-module resource falsely matched %+v, want absent", res)
	}
	if res := got["u-f1c-registry"]; res.TargetKind != ConfigMatchTargetModule || res.TargetUID != "mod-db-cluster" {
		t.Fatalf("F1c registry module = %+v, want TerraformModule mod-db-cluster (never tf-vpc TerraformResource)", res)
	}
	if res := got["u-f6b-mixed"]; !res.Ambiguous {
		t.Fatalf("F6b mixed local+external = %+v, want Ambiguous=true", res)
	}
}

func TestExternalModuleLookupRowsDeduplicateBeforeBoltQueries(t *testing.T) {
	t.Parallel()

	matcher := testExternalModuleSourceMatcher()
	queries := []TerraformStateExternalModuleMatchQuery{
		{UID: "uid-rds-0", OwningRepoID: "repo-stack", ModuleAddress: "module.rds", ModuleNames: []string{"rds"}, ResourceName: "aws_rds_cluster_instance.this"},
		{UID: "uid-rds-1", OwningRepoID: "repo-stack", ModuleAddress: "module.rds", ModuleNames: []string{"rds"}, ResourceName: "aws_rds_cluster_instance.this"},
		{UID: "uid-rds-2", OwningRepoID: "repo-stack", ModuleAddress: "module.rds", ModuleNames: []string{"rds"}, ResourceName: "aws_rds_cluster_instance.this"},
	}
	declRows := BuildExternalModuleDeclarationLookupRows(queries)
	if len(declRows) != 1 {
		t.Fatalf("BuildExternalModuleDeclarationLookupRows() len = %d, want 1 deduplicated row: %+v", len(declRows), declRows)
	}
	modCands := []ExternalModuleDeclarationCandidate{
		{OwningRepoID: "repo-stack", ModuleName: "rds", TargetUID: "mod-rds", ModuleSource: "git::https://github.com/org/tf-rds.git//modules/cluster?ref=v1.0", ModulePath: "main.tf"},
	}
	plan := PlanExternalModuleMatchResolution(queries, modCands, matcher)
	if len(plan.ResourceLookupRows()) != 1 {
		t.Fatalf("ResourceLookupRows() len = %d, want 1 deduplicated row: %+v", len(plan.ResourceLookupRows()), plan.ResourceLookupRows())
	}
	resCands := []ExternalModuleResourceCandidate{{
		OwningRepoID:               "repo-stack",
		Address:                    "aws_rds_cluster_instance.this",
		TargetUID:                  "res-rds-this",
		TargetRepoID:               "repo-tf-rds",
		TargetRelativePath:         "modules/cluster/main.tf",
		TargetRepoNormalizedRemote: "https://github.com/org/tf-rds",
	}}
	got := CompleteExternalModuleMatchResolution(queries, plan, resCands, matcher)
	for _, uid := range []string{"uid-rds-0", "uid-rds-1", "uid-rds-2"} {
		if got[uid].TargetKind != ConfigMatchTargetResource || got[uid].TargetUID != "res-rds-this" {
			t.Fatalf("fanned result for %s = %+v, want TerraformResource res-rds-this", uid, got[uid])
		}
	}
}

func TestPlanExternalModuleMatchResolutionFailsClosedWithNilIsExternalSource(t *testing.T) {
	t.Parallel()

	queries := []TerraformStateExternalModuleMatchQuery{
		{UID: "u-reg", OwningRepoID: "repo-stack", ModuleAddress: "module.db", ModuleNames: []string{"db"}, ResourceName: "aws_rds_cluster_instance.this"},
		{UID: "u-git", OwningRepoID: "repo-stack", ModuleAddress: "module.rds", ModuleNames: []string{"rds"}, ResourceName: "aws_rds_cluster_instance.this"},
	}
	modCands := []ExternalModuleDeclarationCandidate{
		{OwningRepoID: "repo-stack", ModuleName: "db", TargetUID: "mod-db", ModuleSource: "registry.example/org/rds/aws", ModulePath: "main.tf"},
		{OwningRepoID: "repo-stack", ModuleName: "rds", TargetUID: "mod-rds", ModuleSource: "git::https://github.com/org/tf-rds.git//modules/cluster?ref=v1.0", ModulePath: "main.tf"},
	}
	resCands := []ExternalModuleResourceCandidate{{
		OwningRepoID:               "repo-stack",
		Address:                    "aws_rds_cluster_instance.this",
		TargetUID:                  "res-rds-this",
		TargetRepoID:               "repo-tf-rds",
		TargetRelativePath:         "modules/cluster/main.tf",
		TargetRepoNormalizedRemote: "https://github.com/org/tf-rds",
	}}

	var zeroMatcher ExternalModuleSourceMatcher
	plan := PlanExternalModuleMatchResolution(queries, modCands, zeroMatcher)
	if len(plan.ResourceLookupRows()) != 0 {
		t.Fatalf("ResourceLookupRows() = %+v, want 0 when IsExternalSource is nil", plan.ResourceLookupRows())
	}
	got := CompleteExternalModuleMatchResolution(queries, plan, resCands, zeroMatcher)
	if len(got) != 0 {
		t.Fatalf("CompleteExternalModuleMatchResolution() = %+v, want empty when IsExternalSource is nil", got)
	}
}

func TestPlanExternalModuleMatchResolutionScopesToBackendStackDir(t *testing.T) {
	t.Parallel()
	matcher := testExternalModuleSourceMatcher()
	const (
		backendQA   = "backend-uid-qa"
		backendProd = "backend-uid-prod"
		backendJSON = "backend-uid-json"
		backendHCL  = "backend-uid-hcl"
	)
	queries := []TerraformStateExternalModuleMatchQuery{
		{UID: "u-qa-unique", OwningRepoID: "repo-mono", BackendUID: backendQA, ModuleAddress: "module.api_gateway_package_manager", ModuleNames: []string{"api_gateway_package_manager"}, ResourceName: "aws_lambda_function.this"},
		{UID: "u-prod-unique", OwningRepoID: "repo-mono", BackendUID: backendProd, ModuleAddress: "module.api_gateway_package_manager", ModuleNames: []string{"api_gateway_package_manager"}, ResourceName: "aws_lambda_function.this"},
		{UID: "u-qa-deleted", OwningRepoID: "repo-mono", BackendUID: backendQA, ModuleAddress: "module.deleted_mod", ModuleNames: []string{"deleted_mod"}, ResourceName: "aws_s3_bucket.x"},
		{UID: "u-json-deleted", OwningRepoID: "repo-mono", BackendUID: backendJSON, ModuleAddress: "module.deleted_mod", ModuleNames: []string{"deleted_mod"}, ResourceName: "aws_s3_bucket.x"},
		{UID: "u-hcl-fallback", OwningRepoID: "repo-mono", BackendUID: backendHCL, ModuleAddress: "module.deleted_mod", ModuleNames: []string{"deleted_mod"}, ResourceName: "aws_s3_bucket.x"},
		{UID: "u-qa-dup", OwningRepoID: "repo-mono", BackendUID: backendQA, ModuleAddress: "module.dup", ModuleNames: []string{"dup"}, ResourceName: "aws_s3_bucket.y"},
		{UID: "u-nested", OwningRepoID: "repo-mono", BackendUID: backendQA, ModuleAddress: "module.vpc.module.subnets", ModuleNames: []string{"subnets", "vpc"}, ResourceName: "aws_subnet.priv"},
	}
	qaPath := "environments/qa/backend.tf"
	prodPath := "environments/prod/backend.tf"
	jsonPath := "environments/qa/backend.tf.json"
	hclPath := "environments/qa/terragrunt.hcl"
	modCands := []ExternalModuleDeclarationCandidate{
		{OwningRepoID: "repo-mono", BackendUID: backendQA, BackendPath: qaPath, ModuleName: "api_gateway_package_manager", TargetUID: "mod-dev-apigw", ModuleSource: "terraform-aws-modules/apigateway-v2/aws", ModulePath: "environments/dev/resources.tf"},
		{OwningRepoID: "repo-mono", BackendUID: backendQA, BackendPath: qaPath, ModuleName: "api_gateway_package_manager", TargetUID: "mod-qa-apigw", ModuleSource: "terraform-aws-modules/apigateway-v2/aws", ModulePath: "environments/qa/resources.tf"},
		{OwningRepoID: "repo-mono", BackendUID: backendQA, BackendPath: qaPath, ModuleName: "api_gateway_package_manager", TargetUID: "mod-prod-apigw", ModuleSource: "terraform-aws-modules/apigateway-v2/aws", ModulePath: "environments/prod/resources.tf"},
		{OwningRepoID: "repo-mono", BackendUID: backendProd, BackendPath: prodPath, ModuleName: "api_gateway_package_manager", TargetUID: "mod-dev-apigw", ModuleSource: "terraform-aws-modules/apigateway-v2/aws", ModulePath: "environments/dev/resources.tf"},
		{OwningRepoID: "repo-mono", BackendUID: backendProd, BackendPath: prodPath, ModuleName: "api_gateway_package_manager", TargetUID: "mod-qa-apigw", ModuleSource: "terraform-aws-modules/apigateway-v2/aws", ModulePath: "environments/qa/resources.tf"},
		{OwningRepoID: "repo-mono", BackendUID: backendProd, BackendPath: prodPath, ModuleName: "api_gateway_package_manager", TargetUID: "mod-prod-apigw", ModuleSource: "terraform-aws-modules/apigateway-v2/aws", ModulePath: "environments/prod/resources.tf"},
		{OwningRepoID: "repo-mono", BackendUID: backendQA, BackendPath: qaPath, ModuleName: "deleted_mod", TargetUID: "mod-prod-del", ModuleSource: "terraform-aws-modules/s3-bucket/aws", ModulePath: "environments/prod/resources.tf"},
		{OwningRepoID: "repo-mono", BackendUID: backendJSON, BackendPath: jsonPath, ModuleName: "deleted_mod", TargetUID: "mod-prod-del", ModuleSource: "terraform-aws-modules/s3-bucket/aws", ModulePath: "environments/prod/resources.tf"},
		{OwningRepoID: "repo-mono", BackendUID: backendHCL, BackendPath: hclPath, ModuleName: "deleted_mod", TargetUID: "mod-prod-del", ModuleSource: "terraform-aws-modules/s3-bucket/aws", ModulePath: "environments/prod/resources.tf"},
		{OwningRepoID: "repo-mono", BackendUID: backendQA, BackendPath: qaPath, ModuleName: "dup", TargetUID: "mod-qa-dup-a", ModuleSource: "registry.example/org/a/aws", ModulePath: "environments/qa/a.tf"},
		{OwningRepoID: "repo-mono", BackendUID: backendQA, BackendPath: qaPath, ModuleName: "dup", TargetUID: "mod-qa-dup-b", ModuleSource: "registry.example/org/b/aws", ModulePath: "environments/qa/b.tf"},
		{OwningRepoID: "repo-mono", BackendUID: backendQA, BackendPath: qaPath, ModuleName: "subnets", TargetUID: "mod-subnets", ModuleSource: "terraform-aws-modules/vpc/aws", ModulePath: "modules/vpc/main.tf"},
	}
	got := reduceExternalModuleMatchCandidates(queries, nil, modCands, matcher)
	if got["u-qa-unique"].TargetUID != "mod-qa-apigw" || got["u-qa-unique"].Ambiguous {
		t.Fatalf("u-qa-unique = %+v, want unique mod-qa-apigw", got["u-qa-unique"])
	}
	if got["u-prod-unique"].TargetUID != "mod-prod-apigw" || got["u-prod-unique"].Ambiguous {
		t.Fatalf("u-prod-unique = %+v, want unique mod-prod-apigw without cross-backend bleed", got["u-prod-unique"])
	}
	if _, exists := got["u-qa-deleted"]; exists {
		t.Fatalf("u-qa-deleted borrowed prod declaration: %+v", got["u-qa-deleted"])
	}
	if _, exists := got["u-json-deleted"]; exists {
		t.Fatalf("u-json-deleted (.tf.json) borrowed prod declaration: %+v", got["u-json-deleted"])
	}
	if got["u-hcl-fallback"].TargetUID != "mod-prod-del" || got["u-hcl-fallback"].Ambiguous {
		t.Fatalf("u-hcl-fallback = %+v, want repo-wide fallback mod-prod-del for empty Terragrunt stack", got["u-hcl-fallback"])
	}
	if !got["u-qa-dup"].Ambiguous {
		t.Fatalf("u-qa-dup = %+v, want Ambiguous=true inside qa", got["u-qa-dup"])
	}
	if got["u-nested"].TargetUID != "mod-subnets" || got["u-nested"].Ambiguous {
		t.Fatalf("u-nested inner module = %+v, want unique mod-subnets (repo-wide inner)", got["u-nested"])
	}
	// Lookup rows dedup by backend and carry backend_uid for every sibling stack.
	rows := BuildExternalModuleDeclarationLookupRows(queries)
	seenBackends := map[string]bool{}
	for _, row := range rows {
		if bid, ok := row["backend_uid"].(string); ok {
			seenBackends[bid] = true
		}
	}
	if !seenBackends[backendQA] || !seenBackends[backendProd] {
		t.Fatalf("lookup rows missing sibling backend_uids: %+v", rows)
	}
	if !strings.Contains(TerraformStateExternalModuleDeclarationCandidatesCypher, "OPTIONAL MATCH (b:TerraformBackend {uid: row.backend_uid})") ||
		!strings.Contains(TerraformStateExternalModuleDeclarationCandidatesCypher, "COALESCE(b.relative_path, b.path, '') AS backend_path") ||
		strings.Contains(TerraformStateExternalModuleDeclarationCandidatesCypher, "WITH") {
		t.Fatalf("declaration cypher missing backend anchor or carries WITH:\n%s", TerraformStateExternalModuleDeclarationCandidatesCypher)
	}
	// Without BackendUID, repo-wide ambiguity is preserved.
	repoWideQueries := []TerraformStateExternalModuleMatchQuery{
		{UID: "u-wide", OwningRepoID: "repo-mono", ModuleAddress: "module.api_gateway_package_manager", ModuleNames: []string{"api_gateway_package_manager"}, ResourceName: "aws_lambda_function.this"},
	}
	var wideCands []ExternalModuleDeclarationCandidate
	for _, c := range modCands {
		c.BackendUID, c.BackendPath = "", ""
		wideCands = append(wideCands, c)
	}
	wide := reduceExternalModuleMatchCandidates(repoWideQueries, nil, wideCands, matcher)
	if !wide["u-wide"].Ambiguous {
		t.Fatalf("repo-wide without backend = %+v, want Ambiguous=true", wide["u-wide"])
	}
}

// reduceExternalModuleMatchCandidates deterministically reduces owning-repo
// module declaration candidates and cross-repo resource candidates into one
// TerraformStateExternalModuleMatchResult per query UID.
//
// Resolution order (strictly fail-closed on any ambiguity):
//  1. Resolve the owning repo's :TerraformModule declaration first (tracking
//     both local and external declarations at the innermost matching module
//     name):
//     - Absent or repo-local -> no match (never falls back to USES_MODULE).
//     - Multiple declarations (2+ external or local+external) -> Ambiguous.
//  2. Only when the single resolved declaration is an external git or
//     cross-repo-local source, filter USES_MODULE cross-repo
//     :TerraformResource candidates by target repo identity and //subdir:
//     - 1 distinct matching target_uid -> ConfigMatchTargetResource / external_module_resource
//     - >1 distinct matching target_uid -> Ambiguous (never falls back to TerraformModule)
//  3. Otherwise (opaque registry/archive, or unindexed git/cross-repo-local) ->
//     ConfigMatchTargetModule / external_module_declaration.
func reduceExternalModuleMatchCandidates(
	queries []TerraformStateExternalModuleMatchQuery,
	resourceCandidates []ExternalModuleResourceCandidate,
	moduleCandidates []ExternalModuleDeclarationCandidate,
	matcher ExternalModuleSourceMatcher,
) map[string]TerraformStateExternalModuleMatchResult {
	plan := PlanExternalModuleMatchResolution(queries, moduleCandidates, matcher)
	return CompleteExternalModuleMatchResolution(queries, plan, resourceCandidates, matcher)
}
