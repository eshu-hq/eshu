// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// frozenRelationshipsNonTestFiles is the exact allowlist of ALL non-test .go
// files permitted anywhere under go/internal/relationships/. New IaC/CI format
// parsers (for example Pulumi, CDK, or Nomad — regardless of whether named
// pulumi_evidence.go or pulumi.go) belong in eshu-parser emitting structured
// facts under docs/internal/design/iac-fact-schema-cutover-contract.md, never
// as a new file in core (#13751). When a legacy extractor is retired, remove
// it from this allowlist so the ratchet only shrinks.
var frozenRelationshipsNonTestFiles = map[string]struct{}{
	"ansible_evidence.go":                                 {},
	"argocd_document_parse.go":                            {},
	"argocd_evidence.go":                                  {},
	"argocd_generator_config.go":                          {},
	"argocd_template_params.go":                           {},
	"catalog_matcher.go":                                  {},
	"chef_evidence.go":                                    {},
	"confidence.go":                                       {},
	"crossplane_package_evidence.go":                      {},
	"doc.go":                                              {},
	"docker_compose_evidence.go":                          {},
	"dockerfile_evidence.go":                              {},
	"evidence.go":                                         {},
	"evidence_aggregation_order.go":                       {},
	"evidence_canonical.go":                               {},
	"evidence_content_index.go":                           {},
	"evidence_edge_fields.go":                             {},
	"first_party_refs.go":                                 {},
	"flux_evidence.go":                                    {},
	"gcp_evidence.go":                                     {},
	"github_actions_evidence.go":                          {},
	"helm_kustomize_precision.go":                         {},
	"jenkins_evidence.go":                                 {},
	"kustomize_yaml_evidence.go":                          {},
	"packer_evidence.go":                                  {},
	"puppet_evidence.go":                                  {},
	"resolver.go":                                         {},
	"salt_evidence.go":                                    {},
	"structured_family_evidence.go":                       {},
	"terraform_evidence.go":                               {},
	"terraform_iam_evidence.go":                           {},
	"terraform_runtime_service_evidence.go":               {},
	"terraform_schema.go":                                 {},
	"terraform_source_match.go":                           {},
	"terragrunt_helper_evidence.go":                       {},
	"tfconfig/doc.go":                                     {},
	"tfconfig/file.go":                                    {},
	"tfconfig/parse.go":                                   {},
	"tfconfig/parsed.go":                                  {},
	"tfstatebackend/canonicalwriter/doc.go":               {},
	"tfstatebackend/canonicalwriter/ownership_outcome.go": {},
	"tfstatebackend/doc.go":                               {},
	"tfstatebackend/resolver.go":                          {},
	"tfstatebackend/state_key.go":                         {},
	"yaml_iac_evidence.go":                                {},
}

// lineCapSplitFiles is the reviewed path for splitting an ALREADY-frozen file
// that nears the repo's 800-line filelength cap: each entry maps a new
// non-test file (relative to this package) to the frozen parent it was carved
// from. A split file must name a parent present in
// frozenRelationshipsNonTestFiles and must import no raw YAML or HCL v2
// parser (it is not in frozenRawYAMLImportFiles / frozenHCLImportFiles, so the
// import checks reject it). This is NOT a way to add a new IaC/CI parser: a new
// format belongs in eshu-parser. Add an entry here in the same PR as the split
// instead of reaching for //nolint:filelength, and remove it when the parent is
// retired.
var lineCapSplitFiles = map[string]string{}

// frozenRawYAMLImportFiles is the exact allowlist of non-test Go files under
// go/internal/relationships/ still permitted to import a raw YAML parser
// (gopkg.in/yaml.v3, go.yaml.in/yaml/v3, gopkg.in/yaml.v2).
// ansible_evidence.go remains allowlisted only until eshu-parser ships
// structured Ansible role/playbook buckets (ansible_role_references,
// ansible_roles, ansible_playbook_imports, ansible_metadata); eshu-parser
// v0.4.0 emits variables and iac_runtime_evidence only. Remove each entry as
// soon as its raw YAML fallback is retired.
var frozenRawYAMLImportFiles = map[string]struct{}{
	"ansible_evidence.go":       {},
	"argocd_template_params.go": {},
	"salt_evidence.go":          {},
	"yaml_iac_evidence.go":      {},
}

// frozenHCLImportFiles is the exact allowlist of non-test Go files under
// go/internal/relationships/ still permitted to import github.com/hashicorp/hcl/v2
// (or any subpackage). No root relationships file may import hcl/v2.
var frozenHCLImportFiles = map[string]struct{}{
	"tfconfig/parse.go": {},
}

// TestRelationshipsBoundaryGuard is the self-enforcing CI architecture gate
// for #13751: it freezes the exact allowlist of all non-test .go files and raw
// YAML / HCL v2 parser imports across go/internal/relationships/ so new IaC
// format parsers cannot grow inside core under any filename.
func TestRelationshipsBoundaryGuard(t *testing.T) {
	t.Parallel()

	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller(0) failed; cannot locate go/internal/relationships/")
	}
	pkgRoot := filepath.Dir(thisFile)

	var nonTestFiles []string
	importsByFile := make(map[string][]string)
	fset := token.NewFileSet()

	err := filepath.WalkDir(pkgRoot, func(current string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if entry.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(pkgRoot, current)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		nonTestFiles = append(nonTestFiles, rel)

		parsed, err := parser.ParseFile(fset, current, nil, parser.ImportsOnly)
		if err != nil {
			return fmt.Errorf("parse imports of %s: %w", rel, err)
		}
		var imports []string
		for _, spec := range parsed.Imports {
			unquoted, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return fmt.Errorf("unquote import in %s: %w", rel, err)
			}
			imports = append(imports, unquoted)
		}
		importsByFile[rel] = imports
		return nil
	})
	if err != nil {
		t.Fatalf("walk relationships package tree: %v", err)
	}

	if len(nonTestFiles) == 0 {
		t.Fatal("found zero non-test Go files under go/internal/relationships/")
	}

	if violations := checkRelationshipsBoundary(nonTestFiles, importsByFile); len(violations) > 0 {
		t.Fatalf("relationships boundary guard failed:\n  - %s", strings.Join(violations, "\n  - "))
	}
}

// TestRelationshipsBoundaryGuardRejectsNewExtractorAndParserImports proves the
// guard fails on every prohibited addition: any new non-test file (suffixed
// _evidence.go or not, e.g. pulumi.go or cdk/cdk.go), a raw YAML import in any
// non-allowlisted file, an hcl/v2 import outside tfconfig/parse.go, or a stale
// allowlist entry after retirement.
func TestRelationshipsBoundaryGuardRejectsNewExtractorAndParserImports(t *testing.T) {
	t.Parallel()

	baselineFiles := sortedMapKeys(frozenRelationshipsNonTestFiles)

	baselineImports := func() map[string][]string {
		return map[string][]string{
			"ansible_evidence.go":       {"gopkg.in/yaml.v3"},
			"argocd_template_params.go": {"gopkg.in/yaml.v3"},
			"salt_evidence.go":          {"gopkg.in/yaml.v3"},
			"yaml_iac_evidence.go":      {"gopkg.in/yaml.v3"},
			"tfconfig/parse.go":         {"github.com/hashicorp/hcl/v2/hclparse"},
		}
	}

	if violations := checkRelationshipsBoundary(baselineFiles, baselineImports()); len(violations) != 0 {
		t.Fatalf("baseline unexpectedly failed boundary guard: %v", violations)
	}

	cases := []struct {
		name        string
		extraFiles  []string
		dropFiles   []string
		extraImport map[string][]string
		dropImport  []string
		wantSubstr  string
	}{
		{
			name:       "new format-specific extractor pulumi_evidence.go",
			extraFiles: []string{"pulumi_evidence.go"},
			wantSubstr: "pulumi_evidence.go",
		},
		{
			name:       "new extractor without _evidence suffix pulumi.go",
			extraFiles: []string{"pulumi.go"},
			wantSubstr: "pulumi.go",
		},
		{
			name:       "new subpackage extractor cdk/cdk.go",
			extraFiles: []string{"cdk/cdk.go"},
			wantSubstr: "cdk/cdk.go",
		},
		{
			name:       "new subpackage extractor cdk/cdk_evidence.go",
			extraFiles: []string{"cdk/cdk_evidence.go"},
			wantSubstr: "cdk/cdk_evidence.go",
		},
		{
			name:        "raw yaml.v3 added to evidence.go",
			extraImport: map[string][]string{"evidence.go": {"gopkg.in/yaml.v3"}},
			wantSubstr:  "evidence.go",
		},
		{
			name:        "go.yaml.in/yaml/v3 added to structured_family_evidence.go",
			extraImport: map[string][]string{"structured_family_evidence.go": {"go.yaml.in/yaml/v3"}},
			wantSubstr:  "structured_family_evidence.go",
		},
		{
			name:        "hcl/v2 imported in terraform_evidence.go",
			extraImport: map[string][]string{"terraform_evidence.go": {"github.com/hashicorp/hcl/v2/hclparse"}},
			wantSubstr:  "terraform_evidence.go",
		},
		{
			name:        "hcl/v2 imported in another tfconfig file",
			extraImport: map[string][]string{"tfconfig/parsed.go": {"github.com/hashicorp/hcl/v2"}},
			wantSubstr:  "tfconfig/parsed.go",
		},
		{
			name:       "stale frozen file entry after deletion",
			dropFiles:  []string{"chef_evidence.go"},
			wantSubstr: "stale frozenRelationshipsNonTestFiles entry \"chef_evidence.go\"",
		},
		{
			name:       "stale raw yaml allowlist entry after retirement",
			dropImport: []string{"ansible_evidence.go"},
			wantSubstr: "stale frozenRawYAMLImportFiles entry \"ansible_evidence.go\"",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dropSet := make(map[string]struct{}, len(tc.dropFiles))
			for _, f := range tc.dropFiles {
				dropSet[f] = struct{}{}
			}
			var files []string
			for _, f := range baselineFiles {
				if _, dropped := dropSet[f]; !dropped {
					files = append(files, f)
				}
			}
			files = append(files, tc.extraFiles...)

			imports := baselineImports()
			for _, f := range tc.dropImport {
				delete(imports, f)
			}
			for file, paths := range tc.extraImport {
				imports[file] = append(append([]string(nil), imports[file]...), paths...)
			}
			violations := checkRelationshipsBoundary(files, imports)
			if len(violations) == 0 {
				t.Fatalf("expected boundary guard violation containing %q, got none", tc.wantSubstr)
			}
			joined := strings.Join(violations, "\n")
			if !strings.Contains(joined, tc.wantSubstr) {
				t.Fatalf("violations %q did not mention %q", joined, tc.wantSubstr)
			}
		})
	}
}

func checkRelationshipsBoundary(nonTestFiles []string, importsByFile map[string][]string) []string {
	return checkRelationshipsBoundaryWithSplits(nonTestFiles, importsByFile, lineCapSplitFiles)
}

func checkRelationshipsBoundaryWithSplits(
	nonTestFiles []string,
	importsByFile map[string][]string,
	splits map[string]string,
) []string {
	var violations []string

	for split, parent := range splits {
		if _, frozen := frozenRelationshipsNonTestFiles[parent]; !frozen {
			violations = append(violations, fmt.Sprintf(
				"lineCapSplitFiles entry %q names parent %q that is not in frozenRelationshipsNonTestFiles: a line-cap split must be carved from an already-frozen file",
				split, parent,
			))
		}
		if _, frozen := frozenRelationshipsNonTestFiles[split]; frozen {
			violations = append(violations, fmt.Sprintf(
				"lineCapSplitFiles entry %q is already in frozenRelationshipsNonTestFiles: drop one of the two entries",
				split,
			))
		}
	}

	seenFiles := make(map[string]struct{}, len(nonTestFiles))
	seenYAML := make(map[string]struct{})
	seenHCL := make(map[string]struct{})

	sortedFiles := append([]string(nil), nonTestFiles...)
	sort.Strings(sortedFiles)

	for _, rel := range sortedFiles {
		seenFiles[rel] = struct{}{}
		if _, allowed := frozenRelationshipsNonTestFiles[rel]; !allowed {
			if _, split := splits[rel]; !split {
				violations = append(violations, fmt.Sprintf(
					"prohibited new non-test file %q under go/internal/relationships/: a NEW IaC/CI format parser belongs in eshu-parser, consuming structured facts (see docs/internal/design/iac-fact-schema-cutover-contract.md); splitting an EXISTING frozen file for the 800-line filelength cap instead needs a reviewed lineCapSplitFiles entry in boundary_guard_test.go, never //nolint:filelength",
					rel,
				))
			}
		}

		for _, imp := range importsByFile[rel] {
			if isRawYAMLImport(imp) {
				seenYAML[rel] = struct{}{}
				if _, allowed := frozenRawYAMLImportFiles[rel]; !allowed {
					violations = append(violations, fmt.Sprintf(
						"prohibited raw YAML import %q in %q: raw YAML parsing is frozen to %v",
						imp, rel, sortedMapKeys(frozenRawYAMLImportFiles),
					))
				}
			}
			if isHCLv2Import(imp) {
				seenHCL[rel] = struct{}{}
				if _, allowed := frozenHCLImportFiles[rel]; !allowed {
					violations = append(violations, fmt.Sprintf(
						"prohibited HCL v2 import %q in %q: HCL v2 parsing is frozen to %v",
						imp, rel, sortedMapKeys(frozenHCLImportFiles),
					))
				}
			}
		}
	}

	for allowed := range frozenRelationshipsNonTestFiles {
		if _, present := seenFiles[allowed]; !present {
			violations = append(violations, fmt.Sprintf(
				"stale frozenRelationshipsNonTestFiles entry %q no longer exists: shrink the allowlist in boundary_guard_test.go",
				allowed,
			))
		}
	}
	for split := range splits {
		if _, present := seenFiles[split]; !present {
			violations = append(violations, fmt.Sprintf(
				"stale lineCapSplitFiles entry %q no longer exists: shrink the table in boundary_guard_test.go",
				split,
			))
		}
	}
	for allowed := range frozenRawYAMLImportFiles {
		if _, present := seenYAML[allowed]; !present {
			violations = append(violations, fmt.Sprintf(
				"stale frozenRawYAMLImportFiles entry %q no longer imports raw YAML: shrink the allowlist in boundary_guard_test.go",
				allowed,
			))
		}
	}
	for allowed := range frozenHCLImportFiles {
		if _, present := seenHCL[allowed]; !present {
			violations = append(violations, fmt.Sprintf(
				"stale frozenHCLImportFiles entry %q no longer imports HCL v2: shrink the allowlist in boundary_guard_test.go",
				allowed,
			))
		}
	}

	sort.Strings(violations)
	return violations
}

func isRawYAMLImport(imp string) bool {
	return imp == "gopkg.in/yaml.v3" ||
		imp == "go.yaml.in/yaml/v3" ||
		imp == "gopkg.in/yaml.v2"
}

func isHCLv2Import(imp string) bool {
	return imp == "github.com/hashicorp/hcl/v2" ||
		strings.HasPrefix(imp, "github.com/hashicorp/hcl/v2/")
}

// TestRelationshipsBoundaryGuardLineCapSplitFiles proves the reviewed
// line-cap split path: a listed split of a frozen parent passes, an unlisted
// new file or a split of a non-frozen parent fails, a split importing raw YAML
// fails, and a stale split entry fails.
func TestRelationshipsBoundaryGuardLineCapSplitFiles(t *testing.T) {
	t.Parallel()

	base := sortedMapKeys(frozenRelationshipsNonTestFiles)
	baseImports := map[string][]string{
		"ansible_evidence.go":       {"gopkg.in/yaml.v3"},
		"argocd_template_params.go": {"gopkg.in/yaml.v3"},
		"salt_evidence.go":          {"gopkg.in/yaml.v3"},
		"yaml_iac_evidence.go":      {"gopkg.in/yaml.v3"},
		"tfconfig/parse.go":         {"github.com/hashicorp/hcl/v2/hclparse"},
	}
	withFile := func(name string) []string { return append(append([]string(nil), base...), name) }

	if v := checkRelationshipsBoundaryWithSplits(
		withFile("ansible_evidence_roles.go"), baseImports,
		map[string]string{"ansible_evidence_roles.go": "ansible_evidence.go"},
	); len(v) != 0 {
		t.Fatalf("reviewed split unexpectedly rejected: %v", v)
	}

	rejected := []struct {
		name    string
		files   []string
		imports map[string][]string
		splits  map[string]string
		want    string
	}{
		{"unlisted split file", withFile("ansible_evidence_roles.go"), baseImports, nil, "lineCapSplitFiles entry in boundary_guard_test.go"},
		{"parent not frozen", withFile("pulumi_more.go"), baseImports, map[string]string{"pulumi_more.go": "pulumi_evidence.go"}, "not in frozenRelationshipsNonTestFiles"},
		{"split imports raw yaml", withFile("ansible_evidence_roles.go"), map[string][]string{
			"ansible_evidence.go":       {"gopkg.in/yaml.v3"},
			"argocd_template_params.go": {"gopkg.in/yaml.v3"},
			"salt_evidence.go":          {"gopkg.in/yaml.v3"},
			"yaml_iac_evidence.go":      {"gopkg.in/yaml.v3"},
			"tfconfig/parse.go":         {"github.com/hashicorp/hcl/v2/hclparse"},
			"ansible_evidence_roles.go": {"gopkg.in/yaml.v3"},
		}, map[string]string{"ansible_evidence_roles.go": "ansible_evidence.go"}, "prohibited raw YAML import"},
		{"stale split entry", base, baseImports, map[string]string{"gone_split.go": "ansible_evidence.go"}, "stale lineCapSplitFiles entry"},
	}
	for _, tc := range rejected {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			joined := strings.Join(checkRelationshipsBoundaryWithSplits(tc.files, tc.imports, tc.splits), "\n")
			if !strings.Contains(joined, tc.want) {
				t.Fatalf("violations %q did not mention %q", joined, tc.want)
			}
		})
	}
}
