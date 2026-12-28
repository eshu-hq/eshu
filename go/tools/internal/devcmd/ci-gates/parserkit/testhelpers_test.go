// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parserkit

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func fixtureRelocatedRustSrcRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go/internal/parser/rust/relocated_test.go"), `package rust_test

import "testing"

func TestCargoDependencyCoverageMatrixMarksCargoFilesCovered(t *testing.T) {}
func TestDefaultEngineParsePathCargoTomlEmitsDependencyEvidence(t *testing.T) {}
func TestDefaultEngineParsePathRustAnnotatesResolvedModules(t *testing.T) {}
func TestDefaultEngineParsePathRustCapturesImplLifetimes(t *testing.T) {}
func TestDefaultEngineParsePathRustEmitsExactFrameworkRouteEntries(t *testing.T) {}
func TestDefaultEngineParsePathRustSkipsNonExactFrameworkRoutes(t *testing.T) {}
`)
	return root
}

func fixtureGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-c", "core.attributesFile=/dev/null"}, args...)
	var cmd *exec.Cmd
	if dir != "" {
		cmd = exec.Command("git", append([]string{"-C", dir}, full...)...)
	} else {
		cmd = exec.Command("git", full...)
	}
	cmd.Env = isolatedGitEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v (dir=%s) failed: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func isolatedGitEnv() []string {
	drop := map[string]bool{
		"GIT_CONFIG_COUNT":                 true,
		"GIT_CONFIG_PARAMETERS":            true,
		"GIT_DIR":                          true,
		"GIT_WORK_TREE":                    true,
		"GIT_INDEX_FILE":                   true,
		"GIT_COMMON_DIR":                   true,
		"GIT_OBJECT_DIRECTORY":             true,
		"GIT_ALTERNATE_OBJECT_DIRECTORIES": true,
		"GIT_DEFAULT_HASH":                 true,
		"GIT_TEMPLATE_DIR":                 true,
		"GIT_ATTR_SOURCE":                  true,
		"GIT_NAMESPACE":                    true,
		"GIT_CEILING_DIRECTORIES":          true,
		"GIT_CONFIG_GLOBAL":                true,
		"GIT_CONFIG_SYSTEM":                true,
		"GIT_ATTR_NOSYSTEM":                true,
		"GIT_TRACE2_EVENT":                 true,
		"GIT_TRACE2_PERF":                  true,
	}
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if drop[k] {
			continue
		}
		env = append(env, kv)
	}
	return append(env,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_ATTR_NOSYSTEM=1",
		"GIT_TRACE2_EVENT=0",
		"GIT_TRACE2_PERF=0",
	)
}

func fixtureAddCommit(t *testing.T, dir, msg string) {
	t.Helper()
	fixtureGit(t, dir, "add", "-A", ".")
	fixtureGit(t, dir, "commit", "-q", "-m", msg)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func writeAppendFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteString(content); err != nil {
		t.Fatalf("append %s: %v", path, err)
	}
}

func initFixtureRepoAt(t *testing.T, dir string) {
	t.Helper()
	fixtureGit(t, dir, "init", "-q")
	fixtureGit(t, dir, "config", "user.email", "test@example.invalid")
	fixtureGit(t, dir, "config", "user.name", "Eshu Test")
	writeRequiredFixtureDocs(t, dir)
	fixtureAddCommit(t, dir, "initial")
}

func runCheckDefault(t *testing.T, dir string) (stdout, stderr string, err error) {
	t.Helper()
	var outBuf, errBuf bytes.Buffer
	err = Check(Options{
		RepoRoot:             dir,
		Base:                 "HEAD~1",
		RelocatedRustSrcRoot: fixtureRelocatedRustSrcRoot(t),
	}, &outBuf, &errBuf)
	return outBuf.String(), errBuf.String(), err
}

func expectCheckPass(t *testing.T, dir string) {
	t.Helper()
	_, errOut, err := runCheckDefault(t, dir)
	if err != nil {
		t.Fatalf("expected verifier to pass in %s, got err=%v\nstderr:\n%s", dir, err, errOut)
	}
}

func expectCheckFail(t *testing.T, dir string) string {
	t.Helper()
	out, errOut, err := runCheckDefault(t, dir)
	if err == nil {
		t.Fatalf("expected verifier to fail in %s, but it passed\nstdout:\n%s", dir, out)
	}
	return errOut
}

func writeRequiredFixtureDocs(t *testing.T, dir string) {
	t.Helper()
	for _, sub := range []string{
		"docs/public/languages",
		"docs/public/reference",
		"go/internal/parser/cloudformation",
		"go/internal/parser/dockerfile",
		"go/internal/parser/hcl",
		"go/internal/parser/yaml",
		"go/internal/relationships",
		"go/internal/query",
		"specs",
	} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", sub, err)
		}
	}

	writeFile(t, filepath.Join(dir, "docs/public/contributing-language-support.md"), fixtureContributingLanguageSupport)
	writeFile(t, filepath.Join(dir, "docs/public/reference/language-query-dsl.md"), fixtureLanguageQueryDSL)
	writeFile(t, filepath.Join(dir, "docs/public/reference/relationship-mapping.md"), fixtureRelationshipMapping)
	writeFile(t, filepath.Join(dir, "docs/public/languages/support-maturity.md"), fixtureSupportMaturityBase+fixtureSupportMaturityParserBackingAppend+fixtureSupportMaturityLanguageLedgerAppend)
	writeFile(t, filepath.Join(dir, "specs/parser-backing-ledger.v1.yaml"), fixtureParserBackingLedgerValid)
	writeFile(t, filepath.Join(dir, "specs/language-feature-parity-ledger.v1.yaml"), fixtureLanguageFeatureLedger)
	writeFile(t, filepath.Join(dir, "docs/public/languages/python.md"), fixturePythonPage)
	writeFile(t, filepath.Join(dir, "docs/public/reference/dead-code-language-maturity.md"), fixtureDeadCodeMaturity)

	for _, rel := range []string{
		"go/internal/parser/cloudformation/parser.go",
		"go/internal/parser/cloudformation/parser_test.go",
		"go/internal/parser/dockerfile/metadata.go",
		"go/internal/parser/dockerfile/metadata_test.go",
		"go/internal/parser/hcl/parser.go",
		"go/internal/parser/hcl/parser_test.go",
		"go/internal/parser/yaml/language.go",
		"go/internal/parser/yaml/language_test.go",
		"go/internal/parser/python_language.go",
		"go/internal/parser/python_language_test.go",
	} {
		writeFile(t, filepath.Join(dir, rel), "package placeholder\n")
	}

	for _, rel := range []string{
		"docs/public/languages/cloudformation.md",
		"docs/public/languages/terraform.md",
		"docs/public/languages/kubernetes.md",
	} {
		writeFile(t, filepath.Join(dir, rel), "# Fixture\n")
	}
}

const fixtureContributingLanguageSupport = `# Contributing Parser Support

## Parser And Language Contribution Checklist

Parse-only behavior is not supported query behavior. Parser claims need parser
tests and a language page update.

## Query DSL And Language Page Updates

Update the language page and Language Query DSL when a query language or entity
type changes.

## Support-Maturity Promotion Rules

Unsupported, partial, and supported claims need matching evidence.

## Dynamic And Framework Guardrails

Dynamic imports, plugin loading, reflection, generated code, and framework roots
stay unclaimed without focused proof.
`

const fixtureLanguageQueryDSL = `# Language Query DSL

## Adding Or Promoting Language Query Support

Parse-only behavior is not supported query behavior. Query changes update this
page and the affected language page.
`

const fixtureRelationshipMapping = `# Relationship Mapping

## Relationship Extractor Contribution Kit

Relationship changes include positive, negative, and ambiguous fixtures plus
query/story proof.
`

const fixtureSupportMaturityBase = `# Parser Support Matrix

| Parser | Parser Class | Grammar Routing | Normalization | Framework Or Root Evidence | Modeled Evidence | Query Surfacing | Real-Repo Validation | End-to-End Indexing |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| Python | ` + "`DefaultEngine (python)`" + ` | supported | supported | derived roots | FastAPI routes | supported | supported | supported |
| JSON Config | ` + "`DefaultEngine (json)`" + ` | - | - | unsupported | JSON metadata only | - | - | - |
`

const fixtureSupportMaturityParserBackingAppend = `
## Parser Backing Ledger

See ` + "`specs/parser-backing-ledger.v1.yaml`" + `.

| Parser Key | Implementation Class | Decision | Evidence |
| --- | --- | --- | --- |
| cloudformation | ` + "`structured-parser-backed-exception`" + ` | Decoded YAML/JSON plus bounded CloudFormation evaluation is the canonical parser. | ` + "`specs/parser-backing-ledger.v1.yaml`" + ` |
| dockerfile | ` + "`structured-parser-backed-exception`" + ` | Dockerfile instruction scanning is the canonical build-manifest parser. | ` + "`specs/parser-backing-ledger.v1.yaml`" + ` |
| hcl | ` + "`structured-parser-backed-exception`" + ` | HashiCorp HCL v2 is the canonical Terraform/Terragrunt parser. | ` + "`specs/parser-backing-ledger.v1.yaml`" + ` |
| yaml | ` + "`structured-parser-backed-exception`" + ` | YAML v3 document decoding is the canonical declarative-data parser. | ` + "`specs/parser-backing-ledger.v1.yaml`" + ` |
`

const fixtureSupportMaturityLanguageLedgerAppend = `
## Language Feature Parity Ledger

See ` + "`specs/language-feature-parity-ledger.v1.yaml`" + `.
`

const fixtureParserBackingLedgerValid = `version: 1
parser_backing:
  - parser: cloudformation
    implementation_class: structured-parser-backed-exception
    no_provider_required: true
    source_files:
      - go/internal/parser/cloudformation/parser.go
    test_files:
      - go/internal/parser/cloudformation/parser_test.go
    docs:
      - docs/public/languages/cloudformation.md
  - parser: dockerfile
    implementation_class: structured-parser-backed-exception
    no_provider_required: true
    source_files:
      - go/internal/parser/dockerfile/metadata.go
    test_files:
      - go/internal/parser/dockerfile/metadata_test.go
    docs:
      - docs/public/languages/support-maturity.md
  - parser: hcl
    implementation_class: structured-parser-backed-exception
    no_provider_required: true
    source_files:
      - go/internal/parser/hcl/parser.go
    test_files:
      - go/internal/parser/hcl/parser_test.go
    docs:
      - docs/public/languages/terraform.md
  - parser: yaml
    implementation_class: structured-parser-backed-exception
    no_provider_required: true
    source_files:
      - go/internal/parser/yaml/language.go
    test_files:
      - go/internal/parser/yaml/language_test.go
    docs:
      - docs/public/languages/kubernetes.md
`

const fixtureLanguageFeatureLedger = `version: 1
language_features:
  - language: python
    docs_claim: docs/public/languages/python.md
    parser_backing: tree-sitter-backed
    no_provider_required: true
    supported_features: [functions]
    partial_features: [django-drf-routes]
    derived_features: []
    source_files:
      - go/internal/parser/python_language.go
    test_files:
      - go/internal/parser/python_language_test.go
    docs:
      - docs/public/languages/python.md
    read_surfaces:
      - execute_language_query
`

const fixturePythonPage = `# Python Parser

| Capability | ID | Status | Extracted Bucket/Key | Required Fields | Graph Surface | Unit Coverage | Integration Coverage | Rationale |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| Functions | ` + "`functions`" + ` | supported | ` + "`functions`" + ` | ` + "`name, line_number`" + ` | ` + "`node:Function`" + ` | ` + "`go/internal/parser/python_language_test.go::TestPythonFunctions`" + ` | Compose-backed fixture verification | - |
| Django/DRF routes | ` + "`django-drf-routes`" + ` | partial | - | - | - | ` + "`go/internal/parser/python_language_test.go::TestPythonFunctions`" + ` | Explicit unsupported-route wording | Not audited as route_entries or HANDLES_ROUTE truth. |
`

const fixtureDeadCodeMaturity = `# Dead Code Language Maturity

## Promotion Rule

Promotions update parser tests, query tests, language pages, and this matrix.
`
