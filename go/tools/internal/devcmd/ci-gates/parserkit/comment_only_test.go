// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parserkit

import (
	"path/filepath"
	"strings"
	"testing"
)

const dslBaseSource = `package query

// ExecuteLanguageQuery documents the DSL entry point.
func ExecuteLanguageQuery() {}
`

func TestDSLCommentOnlyExemption(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		base     string
		head     string
		wantPass bool
	}{
		{
			name: "A-comment-only",
			base: dslBaseSource,
			head: `package query

// ExecuteLanguageQuery documents the DSL entry point.
// Comment-only edit, no behavior change.
func ExecuteLanguageQuery() {}
`,
			wantPass: true,
		},
		{
			name:     "G-trailing-comment",
			base:     "package query\n\nconst languageTrailing = 1 // a\n",
			head:     "package query\n\nconst languageTrailing = 1 // b\n",
			wantPass: true,
		},
		{
			name:     "K-whitespace",
			base:     "package query\n\nconst languageWhitespace = 1\n",
			head:     "package query\n\nconst  languageWhitespace = 1\n",
			wantPass: true,
		},
		{
			name:     "K2-semicolon-boundary",
			base:     "package query\n\nfunc languageBoundary(a, b int) int {\n\tx := a +\n\t\tb\n\treturn x\n}\n",
			head:     "package query\n\nfunc languageBoundary(a, b int) int {\n\tx := a\n\t+b\n\treturn x\n}\n",
			wantPass: false,
		},
		{
			name:     "D-block-comment-added",
			base:     dslBaseSource,
			head:     "package query\n\n// ExecuteLanguageQuery documents the DSL entry point.\n/* block */\nfunc ExecuteLanguageQuery() {}\n",
			wantPass: false,
		},
		{
			name:     "E-gobuild-directive",
			base:     "//go:build linux\n\npackage query\n\nconst languageBuild = 1\n",
			head:     "//go:build darwin\n\npackage query\n\nconst languageBuild = 1\n",
			wantPass: false,
		},
		{
			name:     "F-rawstring-slashslash",
			base:     "package query\n\nconst languageQuery = `\nMATCH (n)\n// keep\nRETURN n\n`\n",
			head:     "package query\n\nconst languageQuery = `\nMATCH (n)\n// changed\nRETURN n\n`\n",
			wantPass: false,
		},
		{
			name:     "H-rawstring-removed-line",
			base:     "package query\n\nconst languageRemoved = `\nSELECT 1\n-- note\n`\n",
			head:     "package query\n\nconst languageRemoved = `\nSELECT 1\n`\n",
			wantPass: false,
		},
		{
			name:     "CGO-preamble",
			base:     "package query\n\n// #include <stdio.h>\nimport \"C\"\n\nconst languageCgo = 1\n",
			head:     "package query\n\n// #include <stdlib.h>\nimport \"C\"\n\nconst languageCgo = 1\n",
			wantPass: false,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			initFixtureRepoAt(t, dir)
			p := filepath.Join(dir, "go/internal/query/language_dsl_base.go")
			writeFile(t, p, tc.base)
			fixtureAddCommit(t, dir, "dsl source baseline")
			writeFile(t, p, tc.head)
			fixtureAddCommit(t, dir, "dsl source change")
			if tc.wantPass {
				expectCheckPass(t, dir)
			} else {
				expectCheckFail(t, dir)
			}
		})
	}

	t.Run("I1-new-file-fails", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		writeFile(t, filepath.Join(dir, "go/internal/query/language_dsl_base.go"), dslBaseSource)
		fixtureAddCommit(t, dir, "dsl source baseline")
		writeFile(t, filepath.Join(dir, "go/internal/query/language_dsl_new.go"), "package query\n// only a comment\n")
		fixtureAddCommit(t, dir, "add new language file")
		expectCheckFail(t, dir)
	})

	t.Run("O-deadcode-comment-fires-deadcode-only", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		p := filepath.Join(dir, "go/internal/query/codemodel/code_dead_code_language_maturity.go")
		writeFile(t, p, "package query\n\n// maturity one\nconst deadCodeX = 1\n")
		fixtureAddCommit(t, dir, "dead-code maturity baseline")
		writeFile(t, p, "package query\n\n// maturity two\nconst deadCodeX = 1\n")
		fixtureAddCommit(t, dir, "dead-code maturity comment-only edit")
		errOut := expectCheckFail(t, dir)
		if !strings.Contains(errOut, "dead-code maturity map changed") {
			t.Fatalf("expected dead-code rule to fire, got:\n%s", errOut)
		}
		if strings.Contains(errOut, "without Language Query DSL") {
			t.Fatalf("language rule must not fire on maturity map, got:\n%s", errOut)
		}
	})

	t.Run("O2-deadcode-with-doc-passes", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		p := filepath.Join(dir, "go/internal/query/codemodel/code_dead_code_language_maturity.go")
		writeFile(t, p, "package query\n\n// maturity one\nconst deadCodeX = 1\n")
		fixtureAddCommit(t, dir, "dead-code maturity baseline")
		writeFile(t, p, "package query\n\n// maturity two\nconst deadCodeX = 1\n")
		writeFile(t, filepath.Join(dir, "docs/public/reference/dead-code-language-maturity.md"), "# Dead Code Language Maturity\n\nUpdated.\n")
		fixtureAddCommit(t, dir, "dead-code maturity edit with doc")
		expectCheckPass(t, dir)
	})

	t.Run("W-dirty-worktree-revert-still-fails", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		p := filepath.Join(dir, "go/internal/query/language_dsl_base.go")
		writeFile(t, p, dslBaseSource)
		fixtureAddCommit(t, dir, "dsl source baseline")
		writeFile(t, p, dslBaseSource+"\nfunc languageQueryEntityType() {}\n")
		fixtureAddCommit(t, dir, "committed code change")
		writeFile(t, p, dslBaseSource) // uncommitted revert
		expectCheckFail(t, dir)
	})

	t.Run("W2-dirty-worktree-extra-edit-still-passes", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		p := filepath.Join(dir, "go/internal/query/language_dsl_base.go")
		writeFile(t, p, dslBaseSource)
		fixtureAddCommit(t, dir, "dsl source baseline")
		commentOnly := dslBaseSource + "// Comment-only edit.\n"
		writeFile(t, p, commentOnly)
		fixtureAddCommit(t, dir, "committed comment-only change")
		writeFile(t, p, commentOnly+"\nfunc languageQueryEntityType() {}\n") // uncommitted edit
		expectCheckPass(t, dir)
	})

	t.Run("P1-parser-comment-only-passes", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		p := filepath.Join(dir, "go/internal/parser/golang/compat.go")
		writeFile(t, p, "package golang\n\n// Old doc pointer.\nfunc Prescan() {}\n")
		fixtureAddCommit(t, dir, "parser source baseline")
		writeFile(t, p, "package golang\n\n// Updated doc pointer.\nfunc Prescan() {}\n")
		fixtureAddCommit(t, dir, "parser comment-only correction")
		expectCheckPass(t, dir)
	})

	t.Run("P2-parser-code-only-fails", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		initFixtureRepoAt(t, dir)
		p := filepath.Join(dir, "go/internal/parser/golang/compat.go")
		writeFile(t, p, "package golang\n\nfunc Prescan() {}\n")
		fixtureAddCommit(t, dir, "parser source baseline")
		writeFile(t, p, "package golang\n\nfunc Prescan() { println(\"changed\") }\n")
		fixtureAddCommit(t, dir, "parser code change without test or doc")
		expectCheckFail(t, dir)
	})
}
