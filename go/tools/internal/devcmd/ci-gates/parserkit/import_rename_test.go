// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parserkit

import (
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func importerSource(pkgClause, importPath, qualifier, route string) string {
	if route == "" {
		route = "route"
	}
	return fmt.Sprintf(`package %s

import (
	"net/http"

	"github.com/eshu-hq/eshu/%s"
)

// languageTracer is seeded from %s.X.
var languageTracer = %s.X

func languageSpan(r *http.Request) {
	_ = %s.X
	_ = "%s"
}
`, pkgClause, importPath, qualifier, qualifier, qualifier, route)
}

func TestInternalImportRenameExemption(t *testing.T) {
	t.Parallel()

	const (
		lang   = "go/internal/query/language_dsl_base.go"
		rel    = "go/internal/relationships/mapper.go"
		oldPkg = "go/internal/query/queryspan"
		newPkg = "go/internal/query/tracing"
	)
	oldSrc := importerSource("query", oldPkg, "queryspan", "")
	newSrc := importerSource("query", newPkg, "tracing", "")

	cases := []struct {
		name     string
		importer string
		baseSrc  string
		headSrc  string
		basePkgs []string
		headPkgs []string
		wantPass bool
	}{
		{
			name:     "R1-real-move",
			importer: lang, baseSrc: oldSrc, headSrc: newSrc,
			basePkgs: []string{oldPkg}, headPkgs: []string{newPkg}, wantPass: true,
		},
		{
			name:     "R2-plus-code-change",
			importer: lang, baseSrc: oldSrc, headSrc: importerSource("query", newPkg, "tracing", "other-route"),
			basePkgs: []string{oldPkg}, headPkgs: []string{newPkg}, wantPass: false,
		},
		{
			name:     "R3-inconsistent-qualifier",
			importer: lang, baseSrc: oldSrc, headSrc: strings.Replace(newSrc, "_ = tracing.X", "_ = tracer.X", 1),
			basePkgs: []string{oldPkg}, headPkgs: []string{newPkg}, wantPass: false,
		},
		{
			name:     "R4-non-internal-import",
			importer: lang,
			baseSrc:  strings.ReplaceAll(oldSrc, "github.com/eshu-hq/eshu/go/internal/query/queryspan", "example.com/lib/queryspan"),
			headSrc:  strings.ReplaceAll(newSrc, "github.com/eshu-hq/eshu/go/internal/query/tracing", "example.com/lib/tracing"),
			basePkgs: []string{oldPkg}, headPkgs: []string{newPkg}, wantPass: false,
		},
		{
			name:     "R5-swap-existing",
			importer: lang,
			baseSrc:  importerSource("query", "go/internal/query/langv1", "langv1", ""),
			headSrc:  importerSource("query", "go/internal/query/langv2", "langv2", ""),
			basePkgs: []string{"go/internal/query/langv1", "go/internal/query/langv2"},
			headPkgs: []string{"go/internal/query/langv1", "go/internal/query/langv2"},
			wantPass: false,
		},
		{
			name:     "R6-same-qualifier-swap",
			importer: lang,
			baseSrc:  importerSource("query", "go/internal/query/v1/parser", "parser", ""),
			headSrc:  importerSource("query", "go/internal/query/v2/parser", "parser", ""),
			basePkgs: []string{"go/internal/query/v1/parser", "go/internal/query/v2/parser"},
			headPkgs: []string{"go/internal/query/v1/parser", "go/internal/query/v2/parser"},
			wantPass: false,
		},
		{
			name:     "R7-onto-preexisting",
			importer: lang, baseSrc: oldSrc, headSrc: newSrc,
			basePkgs: []string{oldPkg, newPkg}, headPkgs: []string{newPkg}, wantPass: false,
		},
		{
			name:     "R8-new-missing",
			importer: lang, baseSrc: oldSrc, headSrc: newSrc,
			basePkgs: []string{oldPkg}, headPkgs: nil, wantPass: false,
		},
		{
			name:     "R11-old-missing",
			importer: lang, baseSrc: oldSrc, headSrc: newSrc,
			basePkgs: nil, headPkgs: []string{newPkg}, wantPass: false,
		},
		{
			name:     "R12-copy-not-move",
			importer: lang, baseSrc: oldSrc, headSrc: newSrc,
			basePkgs: []string{oldPkg}, headPkgs: []string{oldPkg, newPkg}, wantPass: false,
		},
		{
			name:     "R9-relationship-move",
			importer: rel,
			baseSrc:  importerSource("relationships", "go/internal/rtrace/oldspan", "oldspan", ""),
			headSrc:  importerSource("relationships", "go/internal/rtrace/newspan", "newspan", ""),
			basePkgs: []string{"go/internal/rtrace/oldspan"}, headPkgs: []string{"go/internal/rtrace/newspan"},
			wantPass: true,
		},
		{
			name:     "R10-relationship-swap",
			importer: rel,
			baseSrc:  importerSource("relationships", "go/internal/rtrace/oldspan", "oldspan", ""),
			headSrc:  importerSource("relationships", "go/internal/rtrace/newspan", "newspan", ""),
			basePkgs: []string{"go/internal/rtrace/oldspan", "go/internal/rtrace/newspan"},
			headPkgs: []string{"go/internal/rtrace/oldspan", "go/internal/rtrace/newspan"},
			wantPass: false,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			initFixtureRepoAt(t, dir)
			for _, pkgDir := range tc.basePkgs {
				writeFile(t, filepath.Join(dir, pkgDir, "pkg.go"),
					fmt.Sprintf("package %s\n\n// X is a placeholder.\nfunc X() {}\n", path.Base(pkgDir)))
			}
			writeFile(t, filepath.Join(dir, tc.importer), tc.baseSrc)
			fixtureAddCommit(t, dir, "rename baseline")

			for _, pkgDir := range tc.basePkgs {
				if !slices.Contains(tc.headPkgs, pkgDir) {
					fixtureGit(t, dir, "rm", "-q", "-r", pkgDir)
				}
			}
			for _, pkgDir := range tc.headPkgs {
				writeFile(t, filepath.Join(dir, pkgDir, "pkg.go"),
					fmt.Sprintf("package %s\n\n// X is a placeholder.\nfunc X() {}\n", path.Base(pkgDir)))
			}
			writeFile(t, filepath.Join(dir, tc.importer), tc.headSrc)
			fixtureAddCommit(t, dir, "rename change")

			if tc.wantPass {
				expectCheckPass(t, dir)
			} else {
				expectCheckFail(t, dir)
			}
		})
	}
}

func TestInternalPackageContentMoveVerification(t *testing.T) {
	t.Parallel()

	const (
		lang   = "go/internal/query/language_dsl_base.go"
		oldPkg = "go/internal/query/queryspan"
		newPkg = "go/internal/query/tracing"
	)
	oldSrc := importerSource("query", oldPkg, "queryspan", "")
	newSrc := importerSource("query", newPkg, "tracing", "")

	modes := []struct {
		name     string
		mode     string
		wantPass bool
	}{
		{"R13-pure-move-with-file-renames", "pure-rename", true},
		{"R14-replacement-changed-body", "changed-body", false},
		{"R15-replacement-added-file", "added-file", false},
		{"R16-replacement-missing-file", "missing-file", false},
		{"R17-replacement-changed-comment", "changed-doc", false},
		{"R18-replacement-changed-embedded-asset", "changed-asset", false},
		{"R19-raw-string-package-line-rewritten", "raw-clause", false},
		{"R20-pure-move-with-readme-edit", "readme-edit", true},
		{"R21-replacement-changed-nested-asset", "nested-asset", false},
		{"R22-second-godoc-lead-edited", "second-lead", false},
		{"R23-glued-godoc-lead-rewritten", "glued-lead", false},
		{"R24-replacement-changed-nested-go", "nested-go", false},
	}

	for _, tc := range modes {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			initFixtureRepoAt(t, dir)
			writeFile(t, filepath.Join(dir, oldPkg, "doc.go"), "// Package queryspan starts spans.\npackage queryspan\n")
			writeFile(t, filepath.Join(dir, oldPkg, "handlerspan.go"), "package queryspan\n\n// A returns one.\nfunc A() int { return 1 }\n")
			writeFile(t, filepath.Join(dir, oldPkg, "handlerspan_test.go"), "package queryspan_test\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n")
			writeFile(t, filepath.Join(dir, oldPkg, "query.cypher"), "MATCH (n) RETURN n\n")
			writeFile(t, filepath.Join(dir, oldPkg, "README.md"), "# queryspan\n")
			writeFile(t, filepath.Join(dir, oldPkg, "tmpl/t.cypher"), "MATCH (m) RETURN m\n")
			writeFile(t, filepath.Join(dir, oldPkg, "sub/sub.go"), "package sub\n\n// S returns one.\nfunc S() int { return 1 }\n")
			switch tc.mode {
			case "second-lead":
				writeFile(t, filepath.Join(dir, oldPkg, "notes.go"), "// Package queryspan notes.\npackage queryspan\n\n// Package queryspan also.\nvar x = 1\n")
			case "glued-lead":
				writeFile(t, filepath.Join(dir, oldPkg, "glued.go"), "// Package queryspanx is not a lead.\npackage queryspan\n")
			case "raw-clause":
				writeFile(t, filepath.Join(dir, oldPkg, "tmpl.go"), "package queryspan\n\nconst tmpl = `\npackage queryspan\n`\n")
			}
			writeFile(t, filepath.Join(dir, lang), oldSrc)
			fixtureAddCommit(t, dir, "move baseline")

			fixtureGit(t, dir, "rm", "-q", "-r", oldPkg)
			writeFile(t, filepath.Join(dir, newPkg, "doc.go"), "// Package tracing starts spans.\npackage tracing\n")
			writeFile(t, filepath.Join(dir, newPkg, "handler.go"), "package tracing\n\n// A returns one.\nfunc A() int { return 1 }\n")
			writeFile(t, filepath.Join(dir, newPkg, "handler_test.go"), "package tracing_test\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n")
			writeFile(t, filepath.Join(dir, newPkg, "query.cypher"), "MATCH (n) RETURN n\n")
			writeFile(t, filepath.Join(dir, newPkg, "README.md"), "# queryspan\n")
			writeFile(t, filepath.Join(dir, newPkg, "tmpl/t.cypher"), "MATCH (m) RETURN m\n")
			writeFile(t, filepath.Join(dir, newPkg, "sub/sub.go"), "package sub\n\n// S returns one.\nfunc S() int { return 1 }\n")

			switch tc.mode {
			case "second-lead":
				writeFile(t, filepath.Join(dir, newPkg, "notes.go"), "// Package tracing notes.\npackage tracing\n\n// Package tracing also.\nvar x = 1\n")
			case "glued-lead":
				writeFile(t, filepath.Join(dir, newPkg, "glued.go"), "// Package tracingx is not a lead.\npackage tracing\n")
			case "raw-clause":
				writeFile(t, filepath.Join(dir, newPkg, "tmpl.go"), "package tracing\n\nconst tmpl = `\npackage tracing\n`\n")
			case "changed-body":
				writeFile(t, filepath.Join(dir, newPkg, "handler.go"), "package tracing\n\n// A returns one.\nfunc A() int { return 2 }\n")
			case "added-file":
				writeFile(t, filepath.Join(dir, newPkg, "extra.go"), "package tracing\n\n// B returns two.\nfunc B() int { return 2 }\n")
			case "missing-file":
				writeFile(t, filepath.Join(dir, newPkg, "handler.go"), "package tracing\n\n// A returns one.\nfunc A() int { return 1 }\n")
				fixtureAddCommit(t, dir, "prep")
				// Redo cleanly without handler_test.go:
				fixtureGit(t, dir, "reset", "--soft", "HEAD~1")
				fixtureGit(t, dir, "rm", "-q", "-f", filepath.Join(newPkg, "handler_test.go"))
			case "changed-doc":
				writeFile(t, filepath.Join(dir, newPkg, "handler.go"), "package tracing\n\n// A returns 1.\nfunc A() int { return 1 }\n")
			case "changed-asset":
				writeFile(t, filepath.Join(dir, newPkg, "query.cypher"), "MATCH (n) DETACH DELETE n\n")
			case "readme-edit":
				writeFile(t, filepath.Join(dir, newPkg, "README.md"), "# tracing\n\nWas queryspan until #6818.\n")
			case "nested-asset":
				writeFile(t, filepath.Join(dir, newPkg, "tmpl/t.cypher"), "MATCH (m) DETACH DELETE m\n")
			case "nested-go":
				writeFile(t, filepath.Join(dir, newPkg, "sub/sub.go"), "package sub\n\n// S returns one.\nfunc S() int { return 2 }\n")
			}

			writeFile(t, filepath.Join(dir, lang), newSrc)
			fixtureAddCommit(t, dir, "move change")

			if tc.wantPass {
				expectCheckPass(t, dir)
			} else {
				expectCheckFail(t, dir)
			}
		})
	}
}
