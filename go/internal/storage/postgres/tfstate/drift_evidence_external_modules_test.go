// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"encoding/json"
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

	calls, err := extractExternalModuleCalls(context.Background(), repoID, entries)
	if err != nil {
		t.Fatalf("extractExternalModuleCalls() error = %v, want nil", err)
	}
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
	calls, err := extractExternalModuleCalls(context.Background(), "repo-dup", entries)
	if err != nil {
		t.Fatalf("extractExternalModuleCalls() error = %v, want nil", err)
	}
	// Distinct conflicting root-level blocks with the same module_address "module.app"
	// cannot uniquely resolve one ModuleUID, so Ambiguous must be set and neither wins.
	if len(calls) != 1 || !calls[0].Ambiguous {
		t.Fatalf("calls = %+v, want single Ambiguous=true entry for conflicting module.app", calls)
	}
}
