// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/content"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
)

func fixtureModuleCallRowWithMeta(name, source, path, uid string, line int) string {
	raw, err := json.Marshal(map[string]any{
		"name":        name,
		"source":      source,
		"path":        path,
		"uid":         uid,
		"line_number": line,
	})
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func TestExtractExternalModuleCallsPreservesNonLocalClassifications(t *testing.T) {
	t.Parallel()

	const repoID = "repository:r_app"
	derivedGitUID := content.CanonicalEntityID(repoID, "envs/prod/main.tf", "TerraformModule", "vpc_git", 14)

	entries := []moduleCallEntry{
		{name: "local_mod", source: "./modules/net", path: "envs/prod/main.tf", lineNumber: 3},
		{name: "app", source: "terraform-aws-modules/autoscaling/aws", path: "envs/prod/main.tf", uid: "mod-uid-registry", lineNumber: 10},
		{name: "vpc_git", source: "git::https://github.com/org/vpc.git?ref=v1.2.0", path: "envs/prod/main.tf", lineNumber: 14},
		{name: "archive_mod", source: "https://artifacts.example.com/mods/alb.zip", path: "envs/prod/main.tf", uid: "mod-uid-archive", lineNumber: 22},
		{name: "sibling_repo", source: "../../../shared-infra/modules/rds", path: "envs/prod/main.tf", uid: "mod-uid-cross", lineNumber: 30},
		{name: "blank_source", source: "   ", path: "envs/prod/main.tf", uid: "mod-uid-blank", lineNumber: 40},
	}

	calls := extractExternalModuleCalls(context.Background(), repoID, entries)
	if len(calls) != 4 {
		t.Fatalf("len(calls) = %d, want 4; got %+v", len(calls), calls)
	}

	byAddr := make(map[string]ExternalModuleCall, len(calls))
	for _, call := range calls {
		byAddr[call.ModuleAddress] = call
	}

	cases := []struct {
		addr          string
		wantClass     string
		wantSource    string
		wantModuleUID string
		wantRepoID    string
	}{
		{
			addr:          "module.app",
			wantClass:     unresolvedReasonExternalRegistry,
			wantSource:    "terraform-aws-modules/autoscaling/aws",
			wantModuleUID: "mod-uid-registry",
			wantRepoID:    repoID,
		},
		{
			addr:          "module.vpc_git",
			wantClass:     unresolvedReasonExternalGit,
			wantSource:    "git::https://github.com/org/vpc.git?ref=v1.2.0",
			wantModuleUID: derivedGitUID,
			wantRepoID:    repoID,
		},
		{
			addr:          "module.archive_mod",
			wantClass:     unresolvedReasonExternalArchive,
			wantSource:    "https://artifacts.example.com/mods/alb.zip",
			wantModuleUID: "mod-uid-archive",
			wantRepoID:    repoID,
		},
		{
			addr:          "module.sibling_repo",
			wantClass:     unresolvedReasonCrossRepoLocal,
			wantSource:    "../../../shared-infra/modules/rds",
			wantModuleUID: "mod-uid-cross",
			wantRepoID:    repoID,
		},
	}
	for _, tc := range cases {
		got, ok := byAddr[tc.addr]
		if !ok {
			t.Fatalf("missing external module call for %q in %+v", tc.addr, byAddr)
		}
		if got.Classification != tc.wantClass {
			t.Fatalf("%s Classification = %q, want %q", tc.addr, got.Classification, tc.wantClass)
		}
		if got.ModuleSource != tc.wantSource {
			t.Fatalf("%s ModuleSource = %q, want %q", tc.addr, got.ModuleSource, tc.wantSource)
		}
		if got.ModuleUID != tc.wantModuleUID {
			t.Fatalf("%s ModuleUID = %q, want %q", tc.addr, got.ModuleUID, tc.wantModuleUID)
		}
		if got.OwningRepoID != tc.wantRepoID {
			t.Fatalf("%s OwningRepoID = %q, want %q", tc.addr, got.OwningRepoID, tc.wantRepoID)
		}
	}
}

func TestLoadExternalModuleCallsPrefixesNestedLocalCallers(t *testing.T) {
	t.Parallel()

	anchor := tfstatebackend.CommitAnchor{
		RepoID:      "repo-app",
		ScopeID:     "repository:repo-app",
		CommitID:    "gen-1",
		BackendKind: "s3",
		LocatorHash: "hash-1",
	}
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{{fixtureModuleCallsArray(
				fixtureModuleCallRowWithMeta("service", "./modules/service", "envs/prod/main.tf", "mod-local", 5),
				fixtureModuleCallRowWithMeta("app", "terraform-aws-modules/autoscaling/aws", "envs/prod/modules/service/main.tf", "mod-asg-ext", 12),
			)}}},
		},
	}
	loader := PostgresDriftEvidenceLoader{DB: db}

	calls, err := loader.LoadExternalModuleCalls(context.Background(), anchor)
	if err != nil {
		t.Fatalf("LoadExternalModuleCalls() error = %v, want nil", err)
	}
	if len(calls) != 1 {
		t.Fatalf("len(calls) = %d, want 1; got %+v", len(calls), calls)
	}
	if got, want := calls[0].ModuleAddress, "module.service.module.app"; got != want {
		t.Fatalf("ModuleAddress = %q, want %q", got, want)
	}
	if got, want := calls[0].ModuleUID, "mod-asg-ext"; got != want {
		t.Fatalf("ModuleUID = %q, want %q", got, want)
	}
	if got, want := calls[0].Classification, unresolvedReasonExternalRegistry; got != want {
		t.Fatalf("Classification = %q, want %q", got, want)
	}
}

func TestExtractExternalModuleCallsMarksDuplicateAddressAmbiguous(t *testing.T) {
	t.Parallel()

	entries := []moduleCallEntry{
		{name: "app", source: "terraform-aws-modules/autoscaling/aws", path: "a/main.tf", uid: "mod-a", lineNumber: 3},
		{name: "app", source: "terraform-aws-modules/alb/aws", path: "b/main.tf", uid: "mod-b", lineNumber: 3},
	}
	calls := extractExternalModuleCalls(context.Background(), "repo-dup", entries)
	// Distinct conflicting root-level blocks with the same module_address "module.app"
	// cannot uniquely resolve one ModuleUID, so Ambiguous must be set and neither wins.
	if len(calls) != 1 || !calls[0].Ambiguous {
		t.Fatalf("calls = %+v, want single Ambiguous=true entry for conflicting module.app", calls)
	}
}

func TestLoadExternalModuleCallsUsesOverlaidConfigWhenSet(t *testing.T) {
	t.Parallel()

	anchor := tfstatebackend.CommitAnchor{
		RepoID:      "repo-delta",
		ScopeID:     "repository:repo-delta",
		CommitID:    "gen-delta-2",
		BackendKind: "s3",
		LocatorHash: "hash-delta",
	}
	baseEntries := []moduleCallEntry{
		{name: "base_mod", source: "./modules/base_mod", path: "main.tf", uid: "mod-base", lineNumber: 2},
		{name: "app", source: "terraform-aws-modules/autoscaling/aws", path: "modules/base_mod/main.tf", uid: "mod-app-delta", lineNumber: 9},
	}
	prefixMap, confMap, err := buildModulePrefixMapFromEntries(context.Background(), baseEntries, nopUnresolvedRecorder{})
	if err != nil {
		t.Fatalf("buildModulePrefixMapFromEntries() error = %v", err)
	}

	loader := PostgresDriftEvidenceLoader{
		// Deliberately nil DB: delta-active overlay MUST satisfy LoadExternalModuleCalls without falling back.
		OverlaidConfig: func(ctx context.Context, scopeID, generationID string) (OverlaidConfig, error) {
			if scopeID != anchor.ScopeID || generationID != anchor.CommitID {
				t.Fatalf("OverlaidConfig called with (%q, %q), want (%q, %q)", scopeID, generationID, anchor.ScopeID, anchor.CommitID)
			}
			overlaid := NewOverlaidConfig(nil, prefixMap, confMap)
			return overlaid.WithModuleEntries(baseEntries), nil
		},
	}

	calls, err := loader.LoadExternalModuleCalls(context.Background(), anchor)
	if err != nil {
		t.Fatalf("LoadExternalModuleCalls() error = %v, want nil", err)
	}
	if len(calls) != 1 || calls[0].ModuleAddress != "module.base_mod.module.app" || calls[0].ModuleUID != "mod-app-delta" {
		t.Fatalf("calls = %+v, want [module.base_mod.module.app -> mod-app-delta]", calls)
	}
}

func TestClassifyModuleSourceHandlesPrivateRegistrySubmodulesAndBareGit(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		callDir    string
		source     string
		wantCallee string
		wantReason string
	}{
		{
			name:       "private_registry_four_segments",
			callDir:    ".",
			source:     "registry.example/org/rds-cluster/aws",
			wantReason: unresolvedReasonExternalRegistry,
		},
		{
			name:       "private_registry_with_submodule",
			callDir:    ".",
			source:     "registry.example/org/rds-cluster/aws//modules/replica",
			wantReason: unresolvedReasonExternalRegistry,
		},
		{
			name:       "private_registry_with_port",
			callDir:    ".",
			source:     "registry.example:8443/org/rds-cluster/aws",
			wantReason: unresolvedReasonExternalRegistry,
		},
		{
			name:       "public_registry_with_submodule",
			callDir:    ".",
			source:     "terraform-aws-modules/rds/aws//modules/db_instance",
			wantReason: unresolvedReasonExternalRegistry,
		},
		{
			name:       "explicit_tfr_scheme",
			callDir:    ".",
			source:     "tfr:///terraform-aws-modules/rds/aws",
			wantReason: unresolvedReasonExternalRegistry,
		},
		{
			name:       "explicit_tfr_private_registry_two_slashes",
			callDir:    ".",
			source:     "tfr://app.terraform.io/org/rds/aws",
			wantReason: unresolvedReasonExternalRegistry,
		},
		{
			name:       "explicit_tfr_private_registry_with_port_and_submodule",
			callDir:    ".",
			source:     "tfr://registry.example:8443/org/rds/aws//modules/replica?version=1.0",
			wantReason: unresolvedReasonExternalRegistry,
		},
		{
			name:       "https_self_hosted_git_dot_git",
			callDir:    ".",
			source:     "https://git.corp.example/org/tf-rds.git",
			wantReason: unresolvedReasonExternalGit,
		},
		{
			name:       "https_self_hosted_git_dot_git_with_subdir_and_ref",
			callDir:    ".",
			source:     "https://git.corp.example/org/tf-rds.git//modules/cluster?ref=v1.0",
			wantReason: unresolvedReasonExternalGit,
		},
		{
			name:       "bare_github_shorthand_with_subdir",
			callDir:    ".",
			source:     "github.com/org/tf-rds//modules/cluster?ref=v1.0",
			wantReason: unresolvedReasonExternalGit,
		},
		{
			name:       "local_four_segment_directory_not_registry",
			callDir:    ".",
			source:     "modules/platform/vpc/inner",
			wantCallee: "modules/platform/vpc/inner",
		},
		{
			name:       "explicit_tfr_dotless_localhost",
			callDir:    ".",
			source:     "tfr://localhost/org/mod/aws",
			wantReason: unresolvedReasonExternalRegistry,
		},
		{
			name:       "explicit_tfr_dotless_host_with_port",
			callDir:    ".",
			source:     "tfr://registry:5000/org/mod/aws",
			wantReason: unresolvedReasonExternalRegistry,
		},
		{
			name:       "explicit_tfr_dotless_host_with_port_submodule_and_query",
			callDir:    ".",
			source:     "tfr://registry:5000/org/mod/aws//modules/sub?version=1.0",
			wantReason: unresolvedReasonExternalRegistry,
		},
		{
			name:       "bare_four_segment_dotless_host_is_local",
			callDir:    ".",
			source:     "localhost/org/mod/aws",
			wantCallee: "localhost/org/mod/aws",
		},
		{
			name:       "explicit_tfr_localhost_empty_path_not_registry",
			callDir:    ".",
			source:     "tfr://localhost/",
			wantCallee: "tfr:/localhost",
		},
		{
			name:       "explicit_tfr_empty_host_with_port_not_registry",
			callDir:    ".",
			source:     "tfr://:5000/org/mod/aws",
			wantCallee: "tfr:/:5000/org/mod/aws",
		},
		{
			name:       "explicit_tfr_non_numeric_port_not_registry",
			callDir:    ".",
			source:     "tfr://registry:abc/org/mod/aws",
			wantCallee: "tfr:/registry:abc/org/mod/aws",
		},
		{
			name:       "explicit_tfr_leading_dash_host_not_registry",
			callDir:    ".",
			source:     "tfr://-bad/org/mod/aws",
			wantCallee: "tfr:/-bad/org/mod/aws",
		},
		{
			name:       "explicit_tfr_extra_colon_host_not_registry",
			callDir:    ".",
			source:     "tfr://a:b:5000/org/mod/aws",
			wantCallee: "tfr:/a:b:5000/org/mod/aws",
		},
		{
			name:       "explicit_tfr_leading_dot_host_not_registry",
			callDir:    ".",
			source:     "tfr://.bad/org/mod/aws",
			wantCallee: "tfr:/.bad/org/mod/aws",
		},
		{
			name:       "explicit_tfr_trailing_dot_before_port_not_registry",
			callDir:    ".",
			source:     "tfr://bad.:5000/org/mod/aws",
			wantCallee: "tfr:/bad.:5000/org/mod/aws",
		},
		{
			name:       "explicit_tfr_whitespace_host_not_registry",
			callDir:    ".",
			source:     "tfr://bad host/org/mod/aws",
			wantCallee: "tfr:/bad host/org/mod/aws",
		},
		{
			name:       "explicit_tfr_backslash_host_not_registry",
			callDir:    ".",
			source:     `tfr://bad\host/org/mod/aws`,
			wantCallee: `tfr:/bad\host/org/mod/aws`,
		},
		{
			name:       "explicit_tfr_empty_port_not_registry",
			callDir:    ".",
			source:     "tfr://registry:/org/mod/aws",
			wantCallee: "tfr:/registry:/org/mod/aws",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			callee, reason := classifyModuleSource(tc.callDir, tc.source)
			if callee != tc.wantCallee || reason != tc.wantReason {
				t.Fatalf("classifyModuleSource(%q, %q) = (%q, %q), want (%q, %q)", tc.callDir, tc.source, callee, reason, tc.wantCallee, tc.wantReason)
			}
		})
	}
}

func TestMatchExternalModuleCallAndUnindexedAddress(t *testing.T) {
	t.Parallel()

	extByAddr := ExternalModuleCallsByAddress([]ExternalModuleCall{
		{ModuleAddress: "module.db_cluster", ModuleSource: "registry.example/org/rds-cluster/aws", Classification: unresolvedReasonExternalRegistry, ModuleUID: "mod-db"},
		{ModuleAddress: "module.platform.module.cache", ModuleSource: "git::https://github.com/org/tf-cache.git", Classification: unresolvedReasonExternalGit, ModuleUID: "mod-cache"},
		{ModuleAddress: "module.dup", Ambiguous: true},
	})

	call, rel, ok := MatchExternalModuleCall("module.db_cluster.aws_rds_cluster_instance.this[0]", extByAddr)
	if !ok || call.ModuleUID != "mod-db" || rel != "aws_rds_cluster_instance.this" {
		t.Fatalf("registry match = (%+v, %q, %v), want (mod-db, aws_rds_cluster_instance.this, true)", call, rel, ok)
	}

	call, rel, ok = MatchExternalModuleCall(`module.db_cluster["primary.us"].module.replica.aws_rds_cluster_instance.ro[index:0]`, extByAddr)
	if !ok || call.ModuleUID != "mod-db" || rel != "module.replica.aws_rds_cluster_instance.ro" {
		t.Fatalf("nested under registry match = (%+v, %q, %v), want (mod-db, module.replica.aws_rds_cluster_instance.ro, true)", call, rel, ok)
	}

	call, rel, ok = MatchExternalModuleCall("module.platform.module.cache[0].aws_elasticache_cluster.main", extByAddr)
	if !ok || call.ModuleUID != "mod-cache" || rel != "aws_elasticache_cluster.main" {
		t.Fatalf("local-wrapped external match = (%+v, %q, %v), want (mod-cache, aws_elasticache_cluster.main, true)", call, rel, ok)
	}

	call, _, ok = MatchExternalModuleCall("module.dup.aws_s3_bucket.x", extByAddr)
	if !ok || !call.Ambiguous {
		t.Fatalf("ambiguous match = (%+v, %v), want Ambiguous=true", call, ok)
	}

	if _, _, ok := MatchExternalModuleCall("module.deleted_mod.aws_s3_bucket.x", extByAddr); ok {
		t.Fatal("deleted_mod unexpectedly matched")
	}
	if _, _, ok := MatchExternalModuleCall("module..aws_s3_bucket.bad", extByAddr); ok {
		t.Fatal("malformed module address unexpectedly matched")
	}
	if unindexed, ok := UnindexedResourceAddress(`module.vpc["a.b"].aws_subnet.priv[index:1]`); !ok || unindexed != "module.vpc.aws_subnet.priv" {
		t.Fatalf("UnindexedResourceAddress() = (%q, %v), want (module.vpc.aws_subnet.priv, true)", unindexed, ok)
	}
}

func TestParseGitModuleSourceAndLoadConfigByAddressForSubdir(t *testing.T) {
	t.Parallel()

	repoKey, subdir, ok := ParseGitModuleSource("git::https://github.com/Org/tf-rds.git//modules/cluster?ref=v1.2.0")
	if !ok || repoKey != "github.com/org/tf-rds" || subdir != "modules/cluster" {
		t.Fatalf("ParseGitModuleSource() = (%q, %q, %v), want (github.com/org/tf-rds, modules/cluster, true)", repoKey, subdir, ok)
	}
	if _, _, ok := ParseGitModuleSource("registry.example/org/rds-cluster/aws"); ok {
		t.Fatal("ParseGitModuleSource() accepted registry source, want false")
	}

	repos := []IndexedGitModuleRepo{
		{ScopeID: "repository:tf-rds", RepoID: "tf-rds", GenerationID: "gen-rds-1", RemoteURL: "https://github.com/org/tf-rds.git"},
	}
	matched, found, ambiguous := MatchIndexedGitModuleRepo(repoKey, repos)
	if !found || ambiguous || matched.RepoID != "tf-rds" {
		t.Fatalf("MatchIndexedGitModuleRepo() = (%+v, found=%v, amb=%v), want tf-rds", matched, found, ambiguous)
	}
	dupRepos := append(repos, IndexedGitModuleRepo{ScopeID: "repository:tf-rds-fork", RepoID: "tf-rds-fork", GenerationID: "gen-2", RemoteURL: "git@github.com:org/tf-rds.git"})
	if _, found, ambiguous := MatchIndexedGitModuleRepo(repoKey, dupRepos); found || !ambiguous {
		t.Fatalf("duplicate git repo match = (found=%v, amb=%v), want (false, true)", found, ambiguous)
	}

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{{fixtureModuleCallsArray(
				fixtureModuleCallRow("replica", "./replica", "modules/cluster/main.tf"),
			)}}},
			{rows: [][]any{{[]byte(`[
				` + fixtureConfigParserRowAtPath("aws_rds_cluster_instance", "this", "modules/cluster/main.tf") + `,
				` + fixtureConfigParserRowAtPath("aws_rds_cluster_instance", "ro", "modules/cluster/replica/main.tf") + `,
				` + fixtureConfigParserRowAtPath("aws_s3_bucket", "unrelated", "modules/other/main.tf") + `
			]`)}}},
		},
	}
	loader := PostgresDriftEvidenceLoader{DB: db}
	cfg, err := loader.LoadConfigByAddressForSubdir(context.Background(), "repository:tf-rds", "gen-rds-1", "modules/cluster")
	if err != nil {
		t.Fatalf("LoadConfigByAddressForSubdir() error = %v", err)
	}
	if cfg["aws_rds_cluster_instance.this"] == nil {
		t.Fatalf("missing subdir root resource aws_rds_cluster_instance.this in %+v", cfg)
	}
	if cfg["module.replica.aws_rds_cluster_instance.ro"] == nil {
		t.Fatalf("missing nested subdir resource module.replica.aws_rds_cluster_instance.ro in %+v", cfg)
	}
	if cfg["aws_s3_bucket.unrelated"] != nil {
		t.Fatalf("unrelated sibling subdir resource leaked into result: %+v", cfg)
	}
}

func TestNormalizeGitRepoURLStripsExplicitSSHPorts(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw  string
		want string
	}{
		{"ssh://git@github.com:22/org/repo.git", "github.com/org/repo"},
		{"git::ssh://git@git.corp.example:2222/team/tf-rds.git", "git.corp.example/team/tf-rds"},
		{"https://git.corp.example:443/org/tf-rds.git", "git.corp.example/org/tf-rds"},
		{"git@github.com:org/repo.git", "github.com/org/repo"},
		{"https://git.corp.example/org/tf-rds.git", "git.corp.example/org/tf-rds"},
	}
	for _, tc := range cases {
		if got := NormalizeGitRepoURL(tc.raw); got != tc.want {
			t.Errorf("NormalizeGitRepoURL(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
	repoKey, subdir, ok := ParseGitModuleSource("git::ssh://git@github.com:22/org/tf-rds.git//modules/cluster?ref=v1.0")
	if !ok || repoKey != "github.com/org/tf-rds" || subdir != "modules/cluster" {
		t.Fatalf("ParseGitModuleSource(ssh port) = (%q, %q, %v), want (github.com/org/tf-rds, modules/cluster, true)", repoKey, subdir, ok)
	}
}

func TestExtractExternalModuleCallsMarksMixedLocalAndExternalAmbiguous(t *testing.T) {
	t.Parallel()

	entries := []moduleCallEntry{
		{name: "vpc", source: "./modules/vpc", path: "envs/dev/main.tf", uid: "mod-local-vpc", lineNumber: 3},
		{name: "vpc", source: "terraform-aws-modules/vpc/aws", path: "envs/prod/main.tf", uid: "mod-ext-vpc", lineNumber: 3},
	}
	calls := extractExternalModuleCalls(context.Background(), "repo-mono", entries)
	if len(calls) != 1 || !calls[0].Ambiguous || calls[0].ModuleAddress != "module.vpc" {
		t.Fatalf("mixed local+external calls = %+v, want single Ambiguous=true module.vpc", calls)
	}
}

func TestListActiveGitRepositoryScopesQueryExcludesRetiredScopes(t *testing.T) {
	t.Parallel()

	if !strings.Contains(listActiveGitRepositoryScopesQuery, "scope.status = 'active'") {
		t.Fatalf("listActiveGitRepositoryScopesQuery must filter scope.status = 'active' to exclude retired scopes:\n%s", listActiveGitRepositoryScopesQuery)
	}
}

func TestExternalModuleStateResolverUsesOverlaidConfigForSubdir(t *testing.T) {
	t.Parallel()

	// DB only returns active git repo scopes — any fallback to direct DB reads
	// for module/resource payloads would fail because queue has only 1 response.
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{
				{"repository:tf-rds", "tf-rds", "gen-delta-2", "https://github.com/org/tf-rds.git", "org/tf-rds"},
			}},
		},
	}
	modEntries := []moduleCallEntry{
		{name: "replica", source: "./replica", path: "modules/cluster/main.tf", lineNumber: 1},
	}
	resEntries, err := DecodeConfigResourceEntries([]byte(`[
		` + fixtureConfigParserRowAtPath("aws_rds_cluster_instance", "this", "modules/cluster/main.tf") + `,
		` + fixtureConfigParserRowAtPath("aws_rds_cluster_instance", "ro", "modules/cluster/replica/main.tf") + `,
		` + fixtureConfigParserRowAtPath("aws_s3_bucket", "unrelated", "modules/other/main.tf") + `
	]`))
	if err != nil {
		t.Fatalf("DecodeConfigResourceEntries() error = %v", err)
	}

	overlayCalled := 0
	resolver := &ExternalModuleStateResolver{
		Loader: PostgresDriftEvidenceLoader{DB: db},
		OverlaidConfig: func(_ context.Context, scopeID, generationID string) (OverlaidConfig, error) {
			overlayCalled++
			if scopeID != "repository:tf-rds" || generationID != "gen-delta-2" {
				t.Fatalf("OverlaidConfig(%q, %q), want (repository:tf-rds, gen-delta-2)", scopeID, generationID)
			}
			return NewOverlaidConfig(nil, nil, nil).WithModuleEntries(modEntries).WithResourceEntries(resEntries), nil
		},
	}

	extByAddr := ExternalModuleCallsByAddress([]ExternalModuleCall{{
		ModuleAddress:  "module.rds",
		ModuleSource:   "git::https://github.com/org/tf-rds.git//modules/cluster?ref=v2.0",
		Classification: ExternalModuleClassificationExternalGit,
		ModuleUID:      "mod-uid-rds",
	}})

	res, err := resolver.Resolve(context.Background(), "module.rds.module.replica.aws_rds_cluster_instance.ro[0]", extByAddr)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if overlayCalled != 1 {
		t.Fatalf("OverlaidConfig called %d times, want 1", overlayCalled)
	}
	if res.ResolvedResourceRepoID != "tf-rds" || res.ResolvedResourceAddr != "module.replica.aws_rds_cluster_instance.ro" {
		t.Fatalf("Resolve() = %+v, want tf-rds / module.replica.aws_rds_cluster_instance.ro", res)
	}
	// Sibling subdir resource must NOT resolve under modules/cluster.
	sibling, err := resolver.Resolve(context.Background(), "module.rds.aws_s3_bucket.unrelated", extByAddr)
	if err != nil {
		t.Fatalf("Resolve(sibling) error = %v", err)
	}
	if sibling.ResolvedResourceAddr != "" {
		t.Fatalf("sibling subdir resource leaked into overlaid subdir result: %+v", sibling)
	}
}

func TestIsExternalModuleSourceFailsClosedOnBlank(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		filePath string
		source   string
		want     bool
	}{
		{name: "empty_source", filePath: "main.tf", source: "", want: false},
		{name: "whitespace_source", filePath: "main.tf", source: "   \t\n", want: false},
		{name: "local_relative", filePath: "main.tf", source: "./modules/vpc", want: false},
		{name: "local_parent_in_repo", filePath: "envs/prod/main.tf", source: "../modules/vpc", want: false},
		{name: "public_registry", filePath: "main.tf", source: "terraform-aws-modules/vpc/aws", want: true},
		{name: "tfr_dotless_host", filePath: "main.tf", source: "tfr://registry:5000/org/mod/aws", want: true},
		{name: "external_git", filePath: "main.tf", source: "git::https://github.com/org/tf-rds.git", want: true},
		{name: "external_archive", filePath: "main.tf", source: "https://artifacts.example.com/mod.zip", want: true},
		{name: "cross_repo_local", filePath: "main.tf", source: "../shared-infra/modules/rds", want: true},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := IsExternalModuleSource(tc.filePath, tc.source); got != tc.want {
				t.Fatalf("IsExternalModuleSource(%q, %q) = %v, want %v", tc.filePath, tc.source, got, tc.want)
			}
		})
	}
}

func TestExtractExternalModuleCallsMarksMixedBlankAndExternalAmbiguous(t *testing.T) {
	t.Parallel()

	blankEntry := moduleCallEntry{name: "vpc", source: "   ", path: "envs/dev/main.tf", uid: "mod-blank-vpc", lineNumber: 3}
	extEntry := moduleCallEntry{name: "vpc", source: "terraform-aws-modules/vpc/aws", path: "envs/prod/main.tf", uid: "mod-ext-vpc", lineNumber: 3}

	for _, tc := range []struct {
		name    string
		entries []moduleCallEntry
	}{
		{name: "blank_then_external", entries: []moduleCallEntry{blankEntry, extEntry}},
		{name: "external_then_blank", entries: []moduleCallEntry{extEntry, blankEntry}},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			calls := extractExternalModuleCalls(context.Background(), "repo-mono", tc.entries)
			if len(calls) != 1 || !calls[0].Ambiguous || calls[0].ModuleAddress != "module.vpc" {
				t.Fatalf("calls = %+v, want single Ambiguous=true module.vpc", calls)
			}
		})
	}

	if calls := extractExternalModuleCalls(context.Background(), "repo-mono", []moduleCallEntry{blankEntry}); len(calls) != 0 {
		t.Fatalf("lone blank entry calls = %+v, want empty", calls)
	}
	blankName := moduleCallEntry{name: "   ", source: "terraform-aws-modules/vpc/aws", path: "envs/prod/main.tf", uid: "mod-unnamed", lineNumber: 3}
	if calls := extractExternalModuleCalls(context.Background(), "repo-mono", []moduleCallEntry{blankName}); len(calls) != 0 {
		t.Fatalf("blank name entry calls = %+v, want empty", calls)
	}
}

// multiEnvMonorepoEntries builds a three-environment monorepo where every
// environment declares the same external module names from its own stack dir.
func multiEnvMonorepoEntries() []moduleCallEntry {
	var entries []moduleCallEntry
	for _, env := range []string{"dev", "qa", "prod"} {
		entries = append(entries,
			moduleCallEntry{name: "api_gateway_package_manager", source: "terraform-aws-modules/apigateway-v2/aws", path: "environments/" + env + "/resources.tf", uid: "mod-" + env + "-apigw", lineNumber: 10},
			moduleCallEntry{name: "kms_git", source: "git::https://github.com/org/tf-kms.git?ref=v1.0", path: "environments/" + env + "/resources.tf", uid: "mod-" + env + "-kms", lineNumber: 20},
		)
	}
	return entries
}

func TestExtractExternalModuleCallsForStackScopesMultiEnvMonorepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	entries := multiEnvMonorepoEntries()
	repoWide := extractExternalModuleCalls(ctx, "repo-mono", entries)
	for _, call := range repoWide {
		if !call.Ambiguous {
			t.Fatalf("repo-wide call %+v, want Ambiguous=true", call)
		}
	}
	calls := extractExternalModuleCallsForStack(ctx, "repo-mono", entries, "environments/qa/backend.tf")
	byAddr := ExternalModuleCallsByAddress(calls)
	if len(calls) != 2 {
		t.Fatalf("stack calls = %+v, want 2 unique qa calls", calls)
	}
	apigw := byAddr["module.api_gateway_package_manager"]
	if apigw.Ambiguous || apigw.ModuleUID != "mod-qa-apigw" || apigw.SourceFilePath != "environments/qa/resources.tf" {
		t.Fatalf("qa apigw = %+v, want unique mod-qa-apigw", apigw)
	}
	kms := byAddr["module.kms_git"]
	if kms.Ambiguous || kms.ModuleUID != "mod-qa-kms" {
		t.Fatalf("qa kms = %+v, want unique mod-qa-kms", kms)
	}
	overlaid := NewOverlaidConfig(nil, nil, nil).WithModuleEntries(entries)
	ocalls, err := overlaid.ExternalModulesForStack(ctx, "repo-mono", "environments/qa/backend.tf")
	if err != nil || len(ocalls) != 2 || ocalls[0].Ambiguous {
		t.Fatalf("OverlaidConfig.ExternalModulesForStack = %+v, %v", ocalls, err)
	}
	if got := backendStackDir("environments/qa/backend.tf"); got != "environments/qa" {
		t.Fatalf("backendStackDir = %q, want environments/qa", got)
	}
	if got := backendStackDir(""); got != "" {
		t.Fatalf("backendStackDir blank = %q, want empty", got)
	}
	if got := backendStackDir("backend.tf"); got != "." {
		t.Fatalf("backendStackDir root file = %q, want . (repo root stack)", got)
	}
	rootAndSubdir := []moduleCallEntry{
		{name: "vpc", source: "terraform-aws-modules/vpc/aws", path: "main.tf", uid: "mod-root-vpc", lineNumber: 1},
		{name: "vpc", source: "terraform-aws-modules/vpc/aws", path: "examples/complete/main.tf", uid: "mod-ex-vpc", lineNumber: 1},
		{name: "subdir_only", source: "terraform-aws-modules/s3-bucket/aws", path: "environments/prod/main.tf", uid: "mod-prod-s3", lineNumber: 2},
	}
	rootCalls := extractExternalModuleCallsForStack(ctx, "repo-root", rootAndSubdir, "backend.tf")
	rootByAddr := ExternalModuleCallsByAddress(rootCalls)
	if len(rootByAddr) != 1 || rootByAddr["module.vpc"].Ambiguous || rootByAddr["module.vpc"].ModuleUID != "mod-root-vpc" {
		t.Fatalf("repo-root backend.tf calls = %+v, want only unique mod-root-vpc (never colliding with examples or borrowing subdir)", rootByAddr)
	}
}

func TestExtractExternalModuleCallsForStackFailsClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	entries := []moduleCallEntry{
		{name: "deleted_mod", source: "terraform-aws-modules/s3-bucket/aws", path: "environments/prod/resources.tf", uid: "mod-prod-del", lineNumber: 5},
		{name: "kept", source: "terraform-aws-modules/vpc/aws", path: "environments/qa/resources.tf", uid: "mod-qa-kept", lineNumber: 5},
	}
	calls := extractExternalModuleCallsForStack(ctx, "repo-mono", entries, "environments/qa/backend.tf")
	if _, ok := ExternalModuleCallsByAddress(calls)["module.deleted_mod"]; ok {
		t.Fatalf("deleted_mod borrowed from prod: %+v", calls)
	}
	dup := []moduleCallEntry{
		{name: "dup", source: "terraform-aws-modules/a/aws", path: "environments/qa/a.tf", uid: "mod-dup-a", lineNumber: 1},
		{name: "dup", source: "terraform-aws-modules/b/aws", path: "environments/qa/b.tf", uid: "mod-dup-b", lineNumber: 1},
		{name: "dup", source: "terraform-aws-modules/a/aws", path: "environments/prod/a.tf", uid: "mod-prod-a", lineNumber: 1},
	}
	dupCalls := extractExternalModuleCallsForStack(ctx, "repo-mono", dup, "environments/qa/backend.tf")
	if len(dupCalls) != 1 || !dupCalls[0].Ambiguous {
		t.Fatalf("in-stack dup = %+v, want single Ambiguous=true", dupCalls)
	}
	mixed := []moduleCallEntry{
		{name: "mix", source: "./modules/mix", path: "environments/qa/a.tf", uid: "mod-mix-local", lineNumber: 1},
		{name: "mix", source: "terraform-aws-modules/mix/aws", path: "environments/qa/b.tf", uid: "mod-mix-ext", lineNumber: 1},
	}
	mixedCalls := extractExternalModuleCallsForStack(ctx, "repo-mono", mixed, "environments/qa/backend.tf")
	if len(mixedCalls) != 1 || !mixedCalls[0].Ambiguous {
		t.Fatalf("in-stack mixed = %+v, want single Ambiguous=true", mixedCalls)
	}
	tg := extractExternalModuleCallsForStack(ctx, "repo-mono", entries, "environments/qa/terragrunt.hcl")
	if _, ok := ExternalModuleCallsByAddress(tg)["module.deleted_mod"]; ok {
		t.Fatalf("terragrunt with in-stack entries must not fall back: %+v", tg)
	}
	tgEmpty := extractExternalModuleCallsForStack(ctx, "repo-mono", entries, "live/qa/terragrunt.hcl")
	if _, ok := ExternalModuleCallsByAddress(tgEmpty)["module.deleted_mod"]; !ok {
		t.Fatalf("terragrunt empty stackDir should fall back repo-wide: %+v", tgEmpty)
	}
	blank := extractExternalModuleCallsForStack(ctx, "repo-mono", entries, "")
	if _, ok := ExternalModuleCallsByAddress(blank)["module.deleted_mod"]; !ok {
		t.Fatalf("blank backend path should be repo-wide: %+v", blank)
	}
}

func TestExtractExternalModuleCallsForStackNestedLocalToExternal(t *testing.T) {
	t.Parallel()
	entries := []moduleCallEntry{
		{name: "shared", source: "../../shared", path: "environments/qa/main.tf", uid: "mod-qa-shared", lineNumber: 1},
		{name: "kms", source: "terraform-aws-modules/kms/aws", path: "shared/main.tf", uid: "mod-shared-kms", lineNumber: 1},
		{name: "shared", source: "../../shared", path: "environments/prod/main.tf", uid: "mod-prod-shared", lineNumber: 1},
		{name: "prod_only", source: "terraform-aws-modules/rds/aws", path: "environments/prod/main.tf", uid: "mod-prod-rds", lineNumber: 2},
	}
	calls := extractExternalModuleCallsForStack(context.Background(), "repo-mono", entries, "environments/qa/backend.tf")
	byAddr := ExternalModuleCallsByAddress(calls)
	kms, ok := byAddr["module.shared.module.kms"]
	if !ok || kms.Ambiguous || kms.ModuleUID != "mod-shared-kms" {
		t.Fatalf("nested kms = %+v ok=%v, want unique mod-shared-kms via qa shared", kms, ok)
	}
	if _, leaked := byAddr["module.prod_only"]; leaked {
		t.Fatalf("prod module leaked into qa stack: %+v", calls)
	}
}

func TestLoadExternalModuleCallsForStackUsesAnchorBackendPath(t *testing.T) {
	t.Parallel()
	anchor := tfstatebackend.CommitAnchor{
		RepoID: "repo-mono", ScopeID: "repository:repo-mono", CommitID: "gen-1",
		BackendKind: "s3", LocatorHash: "h1", BackendRelativePath: "environments/qa/backend.tf",
	}
	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{{fixtureModuleCallsArray(
		fixtureModuleCallRowWithMeta("api_gateway_package_manager", "terraform-aws-modules/apigateway-v2/aws", "environments/dev/resources.tf", "mod-dev", 10),
		fixtureModuleCallRowWithMeta("api_gateway_package_manager", "terraform-aws-modules/apigateway-v2/aws", "environments/qa/resources.tf", "mod-qa", 10),
		fixtureModuleCallRowWithMeta("api_gateway_package_manager", "terraform-aws-modules/apigateway-v2/aws", "environments/prod/resources.tf", "mod-prod", 10),
	)}}}}}
	loader := PostgresDriftEvidenceLoader{DB: db}
	calls, err := loader.LoadExternalModuleCallsForStack(context.Background(), anchor)
	if err != nil || len(calls) != 1 || calls[0].Ambiguous || calls[0].ModuleUID != "mod-qa" {
		t.Fatalf("LoadExternalModuleCallsForStack = %+v, %v; want unique mod-qa", calls, err)
	}
	db2 := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{{fixtureModuleCallsArray(
		fixtureModuleCallRowWithMeta("api_gateway_package_manager", "terraform-aws-modules/apigateway-v2/aws", "environments/qa/resources.tf", "mod-qa", 10),
		fixtureModuleCallRowWithMeta("api_gateway_package_manager", "terraform-aws-modules/apigateway-v2/aws", "environments/prod/resources.tf", "mod-prod", 10),
	)}}}}}
	calls2, err := PostgresDriftEvidenceLoader{DB: db2}.LoadExternalModuleCalls(context.Background(), anchor)
	if err != nil || len(calls2) != 1 || calls2[0].ModuleUID != "mod-qa" {
		t.Fatalf("LoadExternalModuleCalls(anchor stack) = %+v, %v; want mod-qa", calls2, err)
	}
}

func TestOverlaidConfigExternalModulesRequireHasModules(t *testing.T) {
	t.Parallel()
	entries := multiEnvMonorepoEntries()
	// Entries present but hasModules unset (zero-value overlay): no calls.
	bare := OverlaidConfig{moduleEntries: entries}
	if calls, err := bare.ExternalModulesForStack(context.Background(), "repo-mono", "environments/qa/backend.tf"); err != nil || calls != nil {
		t.Fatalf("hasModules=false ExternalModulesForStack = %+v, %v; want nil, nil", calls, err)
	}
	if calls, err := bare.ExternalModuleCalls(context.Background(), "repo-mono"); err != nil || calls != nil {
		t.Fatalf("hasModules=false ExternalModuleCalls = %+v, %v; want nil, nil", calls, err)
	}
	// hasModules set but no entries: also nil.
	empty := NewOverlaidConfig(nil, nil, nil).WithModuleEntries(nil)
	if calls, err := empty.ExternalModulesForStack(context.Background(), "repo-mono", "environments/qa/backend.tf"); err != nil || calls != nil {
		t.Fatalf("empty entries ExternalModulesForStack = %+v, %v; want nil, nil", calls, err)
	}
}

func TestLoadModuleCallEntriesForCommitPaths(t *testing.T) {
	t.Parallel()
	if _, err := (PostgresDriftEvidenceLoader{}).LoadModuleCallEntriesForCommit(context.Background(), "s", "g"); err == nil {
		t.Fatal("LoadModuleCallEntriesForCommit(nil DB) error = nil, want database required error")
	}
	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{{fixtureModuleCallsArray(
		fixtureModuleCallRowWithMeta("svc", "./modules/svc", "environments/qa/main.tf", "mod-svc", 1),
		fixtureModuleCallRowWithMeta("kms", "terraform-aws-modules/kms/aws", "environments/qa/modules/svc/main.tf", "mod-kms", 2),
	)}}}}}
	bundle, err := (PostgresDriftEvidenceLoader{DB: db}).LoadModuleCallEntriesForCommit(context.Background(), "repository:mono", "gen-1")
	if err != nil {
		t.Fatalf("LoadModuleCallEntriesForCommit() error = %v", err)
	}
	prefixMap, _ := bundle.PrefixMaps(context.Background(), nopUnresolvedRecorder{})
	if got := prefixMap["environments/qa/modules/svc"]; len(got) != 1 || got[0] != "module.svc" {
		t.Fatalf("PrefixMaps = %+v, want module.svc prefix for svc callee", prefixMap)
	}
	calls := bundle.ExternalModulesForStack(context.Background(), "repo-mono", "environments/qa/backend.tf")
	if len(calls) != 1 || calls[0].ModuleAddress != "module.svc.module.kms" || calls[0].ModuleUID != "mod-kms" {
		t.Fatalf("bundle stack calls = %+v, want module.svc.module.kms -> mod-kms", calls)
	}
}
