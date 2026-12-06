// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import "testing"

func TestStructuralChecks(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		check func(root, dir string) ([]string, error)
		files map[string]string
		want  string // substring of a finding; empty means clean
	}{
		{
			name: "dirgate clean", check: dirgateSuppressions,
			files: map[string]string{"pkg/a.go": "package a //nolint:revive // dirgate is fine here\n"},
		},
		{
			name: "dirgate marker", check: dirgateSuppressions, want: "pkg/a.go:1 suppresses dirgate",
			files: map[string]string{"pkg/a.go": "package a //nolint:dirgate // later\n"},
		},
		{
			name: "dirgate marker in a list below", check: dirgateSuppressions, want: "pkg/sub/b_test.go:3",
			files: map[string]string{"pkg/sub/b_test.go": "package b\n\nvar x int //nolint:unused,dirgate\n"},
		},

		{
			name: "pure selection", check: selectionPurity,
			files: map[string]string{"pkg/a.go": "package a\n\nimport \"net/url\"\n\nvar _ = url.Values{}\n"},
		},
		{
			name: "clock", check: selectionPurity, want: "pkg/a.go:3 imports time",
			files: map[string]string{"pkg/a.go": "package a\n\nimport \"time\"\n"},
		},
		{
			name: "environment", check: selectionPurity, want: "imports os",
			files: map[string]string{"pkg/a.go": "package a\n\nimport \"os\"\n"},
		},
		{
			name: "http", check: selectionPurity, want: "imports net/http",
			files: map[string]string{"pkg/a.go": "package a\n\nimport \"net/http\"\n"},
		},
		{
			name: "query", check: selectionPurity, want: "imports example.test/go/internal/query",
			files: map[string]string{"pkg/a.go": "package a\n\nimport \"example.test/go/internal/query\"\n"},
		},
		{
			name: "test file may use the clock", check: selectionPurity,
			files: map[string]string{"pkg/a.go": "package a\n", "pkg/a_test.go": "package a\n\nimport \"time\"\n"},
		},

		{
			name: "documentation only", check: documentationOnly,
			files: map[string]string{"pkg/doc.go": "// Package a is a namespace.\npackage a\n", "pkg/sub/b.go": "package b\n"},
		},
		{
			name: "second file", check: documentationOnly, want: "pkg/a.go: only doc.go may be here",
			files: map[string]string{"pkg/doc.go": "package a\n", "pkg/a.go": "package a\n"},
		},
		{
			name: "declaration", check: documentationOnly, want: "pkg/doc.go:3 declares",
			files: map[string]string{"pkg/doc.go": "package a\n\nconst x = 1\n"},
		},
		{
			name: "import", check: documentationOnly, want: "pkg/doc.go:3 declares",
			files: map[string]string{"pkg/doc.go": "package a\n\nimport _ \"strings\"\n"},
		},
		{
			name: "no doc.go", check: documentationOnly, want: "pkg: no doc.go",
			files: map[string]string{"pkg/README.md": "x\n"},
		},

		{
			name: "no init", check: noInit,
			files: map[string]string{"pkg/a.go": "package a\n\ntype T struct{}\n\nfunc (T) init() {}\n"},
		},
		{
			name: "init registration", check: noInit, want: "pkg/a.go:3 declares func init",
			files: map[string]string{"pkg/a.go": "package a\n\nfunc init() {}\n"},
		},

		{
			name: "one builder", check: exportSurface,
			files: map[string]string{"pkg/a.go": "package a\n\nfunc BuildX() {}\n\nfunc helper() {}\n\ntype hidden struct{}\n"},
		},
		{
			name: "second builder", check: exportSurface, want: "exports 2 functions",
			files: map[string]string{"pkg/a.go": "package a\n\nfunc BuildX() {}\n\nfunc BuildY() {}\n"},
		},
		{
			name: "exported type", check: exportSurface, want: "exports type Result",
			files: map[string]string{"pkg/a.go": "package a\n\nfunc BuildX() {}\n\ntype Result struct{}\n"},
		},
		{
			name: "not a builder", check: exportSurface, want: "exports Run, not a Build function",
			files: map[string]string{"pkg/a.go": "package a\n\nfunc Run() {}\n"},
		},
		{
			name: "multi builders", check: exportMultiBuilderSurface,
			files: map[string]string{"pkg/a.go": "package a\n\nfunc BuildX() {}\n\nfunc BuildY() {}\n"},
		},
		{
			name: "multi builder with type", check: exportMultiBuilderSurface, want: "exports type Result",
			files: map[string]string{"pkg/a.go": "package a\n\nfunc BuildX() {}\n\nfunc BuildY() {}\n\ntype Result struct{}\n"},
		},
		{
			name: "multi builder non-build func", check: exportMultiBuilderSurface, want: "exports Run, not a Build function",
			files: map[string]string{"pkg/a.go": "package a\n\nfunc BuildX() {}\n\nfunc Run() {}\n"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := tt.check(writeTree(t, tt.files), "pkg")
			expect(t, got, err, tt.want)
		})
	}
}
