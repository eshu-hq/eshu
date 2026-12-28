// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parserkit

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiffAndLedgerContracts(t *testing.T) {
	t.Parallel()

	t.Run("plain docs-only passes", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		writeFile(t, filepath.Join(dir, "README.md"), "# docs only\n")
		fixtureAddCommit(t, dir, "docs only")
		expectCheckPass(t, dir)
	})

	t.Run("parser missing docs fails", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		writeFile(t, filepath.Join(dir, "go/internal/parser/new_language.go"), "package parser\nfunc parseNewLanguage() {}\n")
		writeFile(t, filepath.Join(dir, "go/internal/parser/new_language_test.go"), "package parser\nfunc TestNewLanguage(t interface{}) {}\n")
		fixtureAddCommit(t, dir, "parser without docs")
		errOut := expectCheckFail(t, dir)
		if !strings.Contains(errOut, "parser source changed without language/support docs update") {
			t.Fatalf("unexpected stderr:\n%s", errOut)
		}
	})

	t.Run("parser missing tests fails", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		writeFile(t, filepath.Join(dir, "go/internal/parser/new_language.go"), "package parser\nfunc parseNewLanguage() {}\n")
		writeAppendFile(t, filepath.Join(dir, "docs/public/languages/python.md"), "\nDocumented new parser behavior.\n")
		fixtureAddCommit(t, dir, "parser without tests")
		errOut := expectCheckFail(t, dir)
		if !strings.Contains(errOut, "parser source changed without parser *_test.go coverage") {
			t.Fatalf("unexpected stderr:\n%s", errOut)
		}
	})

	t.Run("parser complete passes", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		writeFile(t, filepath.Join(dir, "go/internal/parser/new_language.go"), "package parser\nfunc parseNewLanguage() {}\n")
		writeFile(t, filepath.Join(dir, "go/internal/parser/new_language_test.go"), "package parser\nfunc TestNewLanguage(t interface{}) {}\n")
		writeAppendFile(t, filepath.Join(dir, "docs/public/languages/python.md"), "\nDocumented new parser behavior.\n")
		fixtureAddCommit(t, dir, "parser with docs and tests")
		expectCheckPass(t, dir)
	})

	t.Run("relationship missing docs fails", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		writeFile(t, filepath.Join(dir, "go/internal/relationships/new_evidence.go"), "package relationships\nfunc discoverNewEvidence() {}\n")
		writeFile(t, filepath.Join(dir, "go/internal/relationships/new_evidence_test.go"), "package relationships\nfunc TestDiscoverNewEvidence(t interface{}) {}\n")
		fixtureAddCommit(t, dir, "relationship without docs")
		expectCheckFail(t, dir)
	})

	t.Run("relationship complete passes", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		writeFile(t, filepath.Join(dir, "go/internal/relationships/new_evidence.go"), "package relationships\nfunc discoverNewEvidence() {}\n")
		writeFile(t, filepath.Join(dir, "go/internal/relationships/new_evidence_test.go"), "package relationships\nfunc TestDiscoverNewEvidence(t interface{}) {}\n")
		writeAppendFile(t, filepath.Join(dir, "docs/public/reference/relationship-mapping.md"), "\nDocumented new relationship evidence family.\n")
		fixtureAddCommit(t, dir, "relationship with docs and tests")
		expectCheckPass(t, dir)
	})

	t.Run("relationship comment-only passes", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		writeFile(t, filepath.Join(dir, "go/internal/relationships/gcp_evidence.go"), "package relationships\n\n// Evidence points at the original reducer path.\nfunc Evidence() {}\n")
		fixtureAddCommit(t, dir, "relationship source baseline")
		writeFile(t, filepath.Join(dir, "go/internal/relationships/gcp_evidence.go"), "package relationships\n\n// Evidence points at the current reducer path.\nfunc Evidence() {}\n")
		fixtureAddCommit(t, dir, "relationship comment-only correction")
		expectCheckPass(t, dir)
	})

	t.Run("relationship code-only fails", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		writeFile(t, filepath.Join(dir, "go/internal/relationships/gcp_evidence.go"), "package relationships\n\nfunc Evidence() {}\n")
		fixtureAddCommit(t, dir, "relationship source baseline")
		writeFile(t, filepath.Join(dir, "go/internal/relationships/gcp_evidence.go"), "package relationships\n\nfunc Evidence() { println(\"changed\") }\n")
		fixtureAddCommit(t, dir, "relationship code change without proof")
		expectCheckFail(t, dir)
	})

	t.Run("query missing dsl fails", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		writeFile(t, filepath.Join(dir, "go/internal/query/language/handler.go"), "package language\nfunc languageQueryEntityType() {}\n")
		writeAppendFile(t, filepath.Join(dir, "docs/public/languages/python.md"), "\nDocumented new query behavior.\n")
		fixtureAddCommit(t, dir, "language query without dsl docs")
		expectCheckFail(t, dir)
	})

	t.Run("language inventory exempt passes", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		writeFile(t, filepath.Join(dir, "go/internal/query/repository_language_inventory.go"), "package query\nfunc listRepositoriesByLanguage() {}\n")
		fixtureAddCommit(t, dir, "by-language inventory handler without dsl docs")
		expectCheckPass(t, dir)
	})

	t.Run("content reader language exempt passes", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		writeFile(t, filepath.Join(dir, "go/internal/query/content_reader_language.go"), "package query\nfunc listRepoFilesByLanguage() {}\n")
		fixtureAddCommit(t, dir, "repository-tree files-by-language read without dsl docs")
		expectCheckPass(t, dir)
	})

	t.Run("unsupported framework claim fails", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		writeFile(t, filepath.Join(dir, "docs/public/languages/support-maturity.md"), `# Parser Support Matrix

| Parser | Parser Class | Grammar Routing | Normalization | Framework Or Root Evidence | Modeled Evidence | Query Surfacing | Real-Repo Validation | End-to-End Indexing |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| JSON Config | `+"`DefaultEngine (json)`"+` | - | - | unsupported | JSON metadata only | supported | - | supported |
`)
		fixtureAddCommit(t, dir, "unsupported query claim")
		expectCheckFail(t, dir)
	})

	t.Run("missing language proof fails", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		writeFile(t, filepath.Join(dir, "docs/public/languages/python.md"), `# Python Parser

| Capability | ID | Status | Extracted Bucket/Key | Required Fields | Graph Surface | Unit Coverage | Integration Coverage | Rationale |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| Functions | `+"`functions`"+` | supported | `+"`functions`"+` | `+"`name, line_number`"+` | `+"`node:Function`"+` | `+"`go/internal/parser/python_language_test.go::TestPythonFunctions`"+` | - | - |
`)
		fixtureAddCommit(t, dir, "missing language proof")
		expectCheckFail(t, dir)
	})

	t.Run("parser backing missing fails", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		_ = os.Remove(filepath.Join(dir, "specs/parser-backing-ledger.v1.yaml"))
		writeFile(t, filepath.Join(dir, "docs/public/languages/support-maturity.md"), `# Parser Support Matrix

| Parser | Parser Class | Grammar Routing | Normalization | Framework Or Root Evidence | Modeled Evidence | Query Surfacing | Real-Repo Validation | End-to-End Indexing |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| CloudFormation | `+"`DefaultEngine (yaml)`"+` | - | - | unsupported | template/resource evidence only | - | - | - |
`)
		fixtureAddCommit(t, dir, "missing parser backing ledger")
		expectCheckFail(t, dir)
	})

	t.Run("parser backing incomplete fails", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		writeFile(t, filepath.Join(dir, "specs/parser-backing-ledger.v1.yaml"), `version: 1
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
`)
		writeFile(t, filepath.Join(dir, "docs/public/languages/support-maturity.md"), `# Parser Support Matrix

| Parser | Parser Class | Grammar Routing | Normalization | Framework Or Root Evidence | Modeled Evidence | Query Surfacing | Real-Repo Validation | End-to-End Indexing |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| CloudFormation | `+"`DefaultEngine (yaml)`"+` | - | - | unsupported | template/resource evidence only | - | - | - |

## Parser Backing Ledger

See `+"`specs/parser-backing-ledger.v1.yaml`"+`.

| Parser | Implementation Class | Decision | Evidence |
| --- | --- | --- | --- |
| cloudformation | `+"`structured-parser-backed-exception`"+` | Decoded YAML/JSON plus bounded CloudFormation evaluation is the canonical parser. | `+"`specs/parser-backing-ledger.v1.yaml`"+` |
`)
		fixtureAddCommit(t, dir, "incomplete parser backing ledger")
		expectCheckFail(t, dir)
	})

	t.Run("parser backing bad path fails", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		bad := strings.Replace(fixtureParserBackingLedgerValid, "go/internal/parser/dockerfile/metadata.go", "go/internal/parser/dockerfile/does_not_exist.go", 1)
		writeFile(t, filepath.Join(dir, "specs/parser-backing-ledger.v1.yaml"), bad)
		fixtureAddCommit(t, dir, "stale parser backing ledger path")
		expectCheckFail(t, dir)
	})

	t.Run("language ledger missing fails", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		_ = os.Remove(filepath.Join(dir, "specs/language-feature-parity-ledger.v1.yaml"))
		fixtureAddCommit(t, dir, "missing language feature ledger")
		expectCheckFail(t, dir)
	})

	t.Run("language ledger missing feature fails", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		writeAppendFile(t, filepath.Join(dir, "docs/public/languages/python.md"),
			"| Classes | `classes` | supported | `classes` | `name, line_number` | `node:Class` | `go/internal/parser/python_language_test.go::TestPythonClasses` | Compose-backed fixture verification | - |\n")
		fixtureAddCommit(t, dir, "language docs claim missing ledger feature")
		expectCheckFail(t, dir)
	})

	t.Run("language ledger bad path fails", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		bad := strings.Replace(fixtureLanguageFeatureLedger, "go/internal/parser/python_language.go", "go/internal/parser/does_not_exist.go", 1)
		writeFile(t, filepath.Join(dir, "specs/language-feature-parity-ledger.v1.yaml"), bad)
		fixtureAddCommit(t, dir, "language ledger stale path")
		expectCheckFail(t, dir)
	})

	t.Run("parser backing complete passes", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		writeFile(t, filepath.Join(dir, "specs/parser-backing-ledger.v1.yaml"), fixtureParserBackingLedgerValid)
		writeFile(t, filepath.Join(dir, "docs/public/languages/support-maturity.md"), `# Parser Support Matrix

| Parser | Parser Class | Grammar Routing | Normalization | Framework Or Root Evidence | Modeled Evidence | Query Surfacing | Real-Repo Validation | End-to-End Indexing |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| CloudFormation | `+"`DefaultEngine (yaml)`"+` | - | - | unsupported | template/resource evidence only | - | - | - |
| Dockerfile | `+"`DefaultEngine (dockerfile)`"+` | - | - | unsupported | build-manifest evidence only | - | - | - |
| HCL | `+"`DefaultEngine (hcl)`"+` | supported | supported | non-code evidence | Terraform and Terragrunt evidence | supported | supported | supported |
| YAML | `+"`DefaultEngine (yaml)`"+` | - | - | unsupported | declarative-data evidence only | - | - | - |
`+fixtureSupportMaturityParserBackingAppend+fixtureSupportMaturityLanguageLedgerAppend)
		fixtureAddCommit(t, dir, "complete parser backing ledger")
		expectCheckPass(t, dir)
	})

	t.Run("unreadable language markdown file fails closed", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		brokenPath := filepath.Join(dir, "docs/public/languages/unreadable.md")
		if err := os.Symlink(filepath.Join(dir, "does-not-exist.md"), brokenPath); err != nil {
			t.Fatalf("symlink %s: %v", brokenPath, err)
		}
		var ledgerErr bytes.Buffer
		if validateLanguageFeatureLedger(dir, &ledgerErr) {
			t.Fatalf("expected validateLanguageFeatureLedger to fail on unreadable language markdown")
		}
		if !strings.Contains(ledgerErr.String(), "verify-parser-relationship-kit: read ") {
			t.Fatalf("expected read error diagnostic from validateLanguageFeatureLedger, got:\n%s", ledgerErr.String())
		}
		var tablesErr bytes.Buffer
		if validateLanguagePages(dir, &tablesErr) {
			t.Fatalf("expected validateLanguagePages to fail on unreadable language markdown")
		}
		if !strings.Contains(tablesErr.String(), "verify-parser-relationship-kit: read ") {
			t.Fatalf("expected read error diagnostic from validateLanguagePages, got:\n%s", tablesErr.String())
		}
	})

	t.Run("Run CLI passes against temp fixture repo", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		writeFile(t, filepath.Join(dir, "go/internal/parser/rust/sample_test.go"),
			"package rust_test\n\nimport \"testing\"\n\nfunc TestDefaultEngineParsePathRustSample(t *testing.T) {}\n")
		writeFile(t, filepath.Join(dir, "README.md"), "# temp fixture repo\n")
		fixtureAddCommit(t, dir, "add rust test inventory and readme")
		var outBuf, errBuf bytes.Buffer
		err := Run([]string{"--repo-root", dir, "--base", "HEAD~1"}, &outBuf, &errBuf)
		if err != nil {
			t.Fatalf("Run against temp fixture repo failed: %v\nstderr:\n%s", err, errBuf.String())
		}
		if !strings.Contains(outBuf.String(), "parser, relationship, maturity, and docs gate passed") {
			t.Fatalf("unexpected stdout: %q", outBuf.String())
		}
	})
}
