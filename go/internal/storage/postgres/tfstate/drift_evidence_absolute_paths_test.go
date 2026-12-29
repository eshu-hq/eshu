// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/content"
)

func absModuleEntry(name, source, absPath, relPath, uid string, line int) moduleCallEntry {
	return moduleCallEntry{name: name, source: source, path: absPath, relativePath: relPath, uid: uid, lineNumber: line}
}

func TestExtractExternalModuleCallsForStackAbsoluteParserPaths(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const root = "/workspace/org/infra-stack/"
	entries := []moduleCallEntry{
		absModuleEntry("sqs", "registry.example.com/org/sqs-queue/aws", root+"environments/qa/main.tf", "environments/qa/main.tf", "mod-qa-sqs", 10),
		absModuleEntry("sqs", "registry.example.com/org/sqs-queue/aws", root+"environments/dev/main.tf", "environments/dev/main.tf", "mod-dev-sqs", 10),
		absModuleEntry("sqs", "registry.example.com/org/sqs-queue/aws", root+"shared/main.tf", "shared/main.tf", "mod-shared-sqs", 10),
		absModuleEntry("child", "./sub", root+"environments/qa/main.tf", "environments/qa/main.tf", "mod-qa-child", 2),
		absModuleEntry("nested_ext", "registry.example.com/org/nested/aws", root+"environments/qa/sub/main.tf", "environments/qa/sub/main.tf", "mod-qa-nested", 4),
	}
	calls := extractExternalModuleCallsForStack(ctx, "repo-1", entries, "environments/qa/backend.tf")
	byAddr := ExternalModuleCallsByAddress(calls)
	if len(calls) != 2 {
		t.Fatalf("calls = %+v, want 2 qa calls (not dropped, not ambiguous)", calls)
	}
	sqs := byAddr["module.sqs"]
	if sqs.Ambiguous || sqs.ModuleUID != "mod-qa-sqs" {
		t.Fatalf("module.sqs = %+v, want unique mod-qa-sqs", sqs)
	}
	nested := byAddr["module.child.module.nested_ext"]
	if nested.Ambiguous || nested.ModuleUID != "mod-qa-nested" {
		t.Fatalf("module.child.module.nested_ext = %+v, want unique mod-qa-nested", nested)
	}
	noUID := absModuleEntry("sqs", "registry.example.com/org/sqs-queue/aws", root+"environments/qa/main.tf", "environments/qa/main.tf", "", 7)
	wantUID := content.CanonicalEntityID("repo-1", "environments/qa/main.tf", "TerraformModule", "sqs", 7)
	if got := resolveExternalModuleUID("repo-1", noUID); got != wantUID {
		t.Fatalf("resolveExternalModuleUID = %q, want %q (repo-relative)", got, wantUID)
	}
	if got := noUID.effectiveRelativePath(); got != "environments/qa/main.tf" {
		t.Fatalf("effectiveRelativePath = %q, want environments/qa/main.tf", got)
	}
	legacy := moduleCallEntry{path: "environments/qa/main.tf"}
	if got := legacy.effectiveRelativePath(); got != "environments/qa/main.tf" {
		t.Fatalf("legacy effectiveRelativePath = %q, want path fallback", got)
	}
	// Repo-wide (unrestricted) extraction keeps prefix lookup in parser
	// `path` space, so a nested external under an absolute local callee
	// still carries its caller prefix.
	repoWide := ExternalModuleCallsByAddress(extractExternalModuleCalls(ctx, "repo-1", entries))
	if nested := repoWide["module.child.module.nested_ext"]; nested.ModuleUID != "mod-qa-nested" || nested.Ambiguous {
		t.Fatalf("repo-wide nested = %+v, want unique module.child.module.nested_ext", repoWide)
	}
	// A ../../ local call resolves in repo-relative space from absolute paths.
	sharedEntries := []moduleCallEntry{
		absModuleEntry("shared", "../../shared", root+"environments/qa/main.tf", "environments/qa/main.tf", "mod-qa-shared", 1),
		absModuleEntry("kms", "registry.example.com/org/kms/aws", root+"shared/main.tf", "shared/main.tf", "mod-shared-kms", 1),
		absModuleEntry("shared", "../../shared", root+"environments/dev/main.tf", "environments/dev/main.tf", "mod-dev-shared", 1),
	}
	sharedCalls := ExternalModuleCallsByAddress(extractExternalModuleCallsForStack(ctx, "repo-1", sharedEntries, "environments/qa/backend.tf"))
	if kms := sharedCalls["module.shared.module.kms"]; kms.ModuleUID != "mod-shared-kms" || kms.Ambiguous {
		t.Fatalf("shared kms = %+v, want unique mod-shared-kms via qa", sharedCalls)
	}
}

func absResourceEntryJSON(t *testing.T, resourceType, resourceName, absPath, relPath string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"name": resourceType + "." + resourceName, "resource_type": resourceType,
		"resource_name": resourceName, "path": absPath, "relative_path": relPath,
		"lang": "hcl", "line_number": 1,
	})
	if err != nil {
		t.Fatalf("marshal resource: %v", err)
	}
	return string(raw)
}

func TestOverlaidConfigConfigByAddressForSubdirAbsolutePaths(t *testing.T) {
	t.Parallel()
	const root = "/workspace/org/infra-stack/"
	modEntries := []moduleCallEntry{
		absModuleEntry("replica", "./replica", root+"modules/vpc/main.tf", "modules/vpc/main.tf", "", 1),
	}
	resEntries, err := DecodeConfigResourceEntries([]byte(`[` +
		absResourceEntryJSON(t, "aws_vpc", "this", root+"modules/vpc/main.tf", "modules/vpc/main.tf") + `,` +
		absResourceEntryJSON(t, "aws_subnet", "ro", root+"modules/vpc/replica/main.tf", "modules/vpc/replica/main.tf") + `,` +
		absResourceEntryJSON(t, "aws_s3_bucket", "unrelated", root+"modules/other/main.tf", "modules/other/main.tf") + `]`))
	if err != nil {
		t.Fatalf("DecodeConfigResourceEntries: %v", err)
	}
	overlaid := NewOverlaidConfig(nil, nil, nil).WithModuleEntries(modEntries).WithResourceEntries(resEntries)
	cfg, err := overlaid.ConfigByAddressForSubdir(context.Background(), "modules/vpc")
	if err != nil {
		t.Fatalf("ConfigByAddressForSubdir: %v", err)
	}
	if cfg["aws_vpc.this"] == nil {
		t.Fatalf("missing aws_vpc.this in %+v", cfg)
	}
	if cfg["module.replica.aws_subnet.ro"] == nil {
		t.Fatalf("missing module.replica.aws_subnet.ro in %+v", cfg)
	}
	if cfg["aws_s3_bucket.unrelated"] != nil {
		t.Fatalf("modules/other leaked: %+v", cfg)
	}
}

func TestLoadConfigByAddressForSubdirAbsolutePaths(t *testing.T) {
	t.Parallel()
	const root = "/workspace/org/infra-stack/"
	modPayload := fixtureModuleCallsArray(fixtureModuleCallRow("replica", "./replica", root+"modules/vpc/main.tf"))
	resPayload := []byte(`[` +
		absResourceEntryJSON(t, "aws_vpc", "this", root+"modules/vpc/main.tf", "modules/vpc/main.tf") + `,` +
		absResourceEntryJSON(t, "aws_subnet", "ro", root+"modules/vpc/replica/main.tf", "modules/vpc/replica/main.tf") + `,` +
		absResourceEntryJSON(t, "aws_s3_bucket", "unrelated", root+"modules/other/main.tf", "modules/other/main.tf") + `]`)
	db := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{{modPayload, "modules/vpc/main.tf"}}},
		{rows: [][]any{{resPayload, "modules/vpc/main.tf"}}},
	}}
	loader := PostgresDriftEvidenceLoader{DB: db}
	cfg, err := loader.LoadConfigByAddressForSubdir(context.Background(), "repository:mod", "gen-1", "modules/vpc")
	if err != nil {
		t.Fatalf("LoadConfigByAddressForSubdir: %v", err)
	}
	if cfg["aws_vpc.this"] == nil || cfg["module.replica.aws_subnet.ro"] == nil {
		t.Fatalf("missing subdir resources in %+v", cfg)
	}
	if cfg["aws_s3_bucket.unrelated"] != nil {
		t.Fatalf("modules/other leaked: %+v", cfg)
	}
	resNoRel := []byte(`[` + fixtureConfigParserRowAtPath("aws_vpc", "only", root+"modules/vpc/main.tf") + `]`)
	db2 := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{{modPayload, "modules/vpc/main.tf"}}},
		{rows: [][]any{{resNoRel, "modules/vpc/main.tf"}}},
	}}
	cfg2, err := PostgresDriftEvidenceLoader{DB: db2}.LoadConfigByAddressForSubdir(context.Background(), "repository:mod", "gen-1", "modules/vpc")
	if err != nil {
		t.Fatalf("LoadConfigByAddressForSubdir(no entry relative_path): %v", err)
	}
	if cfg2["aws_vpc.only"] == nil {
		t.Fatalf("file relative_path fallback missing aws_vpc.only in %+v", cfg2)
	}
}

func TestModuleEntriesFromFilePayloadsPreservesRelativePathAndErrors(t *testing.T) {
	t.Parallel()
	payload := fixtureModuleCallsArray(fixtureModuleCallRow("sqs", "registry.example.com/org/sqs-queue/aws", "/workspace/org/infra-stack/environments/qa/main.tf"))
	entries, err := ModuleEntriesFromFilePayloads([]ModuleFilePayload{
		{RelativePath: "environments/qa/main.tf", Payload: payload},
		{RelativePath: "   ", Payload: payload},
	})
	if err != nil {
		t.Fatalf("ModuleEntriesFromFilePayloads: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %+v, want 2", entries)
	}
	if got := entries[0].effectiveRelativePath(); got != "environments/qa/main.tf" {
		t.Fatalf("entries[0] effectiveRelativePath = %q, want file relative path", got)
	}
	if entries[0].path != "/workspace/org/infra-stack/environments/qa/main.tf" {
		t.Fatalf("entries[0].path = %q, want parser path preserved", entries[0].path)
	}
	if got := entries[1].effectiveRelativePath(); got != "/workspace/org/infra-stack/environments/qa/main.tf" {
		t.Fatalf("entries[1] effectiveRelativePath = %q, want parser path fallback on blank relative_path", got)
	}
	if _, err := ModuleEntriesFromFilePayloads([]ModuleFilePayload{{RelativePath: "main.tf", Payload: []byte(`{not-an-array}`)}}); err == nil {
		t.Fatal("ModuleEntriesFromFilePayloads(malformed) error = nil, want decode error")
	}
}

func TestUnrestrictedPrefixMapAndExternalClassificationAgreeOnRepoRootEscape(t *testing.T) {
	t.Parallel()
	entries := []moduleCallEntry{
		{
			name:         "parent",
			source:       "./child",
			path:         "/workspace/org/infra-stack/environments/qa/main.tf",
			relativePath: "environments/qa/main.tf",
			lineNumber:   1,
		},
		{
			name:         "escaped",
			source:       "../../../../sibling-repo/shared-mod",
			path:         "/workspace/org/infra-stack/environments/qa/child/main.tf",
			relativePath: "environments/qa/child/main.tf",
			lineNumber:   5,
		},
	}
	prefixes, _ := buildModulePrefixMapPure(context.Background(), entries, nopUnresolvedRecorder{})
	if len(prefixes) != 1 {
		t.Fatalf("escaped source leaked into local prefix map: %+v", prefixes)
	}
	if got := prefixes["/workspace/org/infra-stack/environments/qa/child"]; len(got) != 1 || got[0] != "module.parent" {
		t.Fatalf("local child prefix = %+v, want [module.parent]", got)
	}
	calls := extractExternalModuleCalls(context.Background(), "repository:r_mono", entries)
	if len(calls) != 1 || calls[0].ModuleAddress != "module.parent.module.escaped" || calls[0].Classification != unresolvedReasonCrossRepoLocal {
		t.Fatalf("unrestricted external calls = %+v, want [module.parent.module.escaped (cross_repo_local)]", calls)
	}
}

func TestDriftCommitQueriesSelectRelativePath(t *testing.T) {
	t.Parallel()
	for name, query := range map[string]string{
		"modules": listModuleCallsForCommitQuery, "resources": listConfigResourcesForCommitQuery,
	} {
		if !strings.Contains(query, "COALESCE(fact.payload->>'relative_path', '')") {
			t.Fatalf("%s query must select COALESCE relative_path:\n%s", name, query)
		}
	}
}
