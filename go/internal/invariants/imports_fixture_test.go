// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeTree writes a throwaway repository and returns its root.
func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func fixtureTree(t *testing.T) *repository {
	t.Helper()
	root := writeTree(t, map[string]string{
		"go/go.mod":          "module example.test/go\n",
		"go/a/a.go":          "package a\n\nimport _ \"example.test/go/b\"\n",
		"go/a/tagged.go":     "//go:build never\n\npackage a\n\nimport _ \"example.test/go/d\"\n",
		"go/a/a_test.go":     "package a_test\n\nimport _ \"example.test/go/c\"\n",
		"go/b/b_test.go":     "package b\n\nimport _ \"example.test/go/d\"\n",
		"go/b/b.go":          "package b\n\nimport _ \"example.test/go/c/deep\"\n",
		"go/c/c.go":          "package c\n\nimport _ \"net/http\"\n",
		"go/c/deep/deep.go":  "package deep\n\nimport _ \"example.org/vendor/sdk/v2\"\n",
		"go/d/d.go":          "package d\n",
		"go/testdata/x/x.go": "not Go",
	})
	repo, err := loadRepository(root)
	if err != nil {
		t.Fatal(err)
	}
	return repo
}

func TestImportBanEvaluation(t *testing.T) {
	t.Parallel()
	repo := fixtureTree(t)
	tests := []struct {
		name    string
		subject string
		target  string
		want    string // substring of the finding; empty means clean
	}{
		{name: "clean ban", subject: "go/d", target: "go/b"},
		{name: "direct import", subject: "go/a", target: "go/b", want: "go/a/a.go:3 imports go/b"},
		{name: "build-tagged file", subject: "go/a", target: "go/d", want: "go/a/tagged.go:5 imports go/d"},
		{name: "indirect import passes a direct ban", subject: "go/a", target: "go/c/deep"},
		{name: "transitive ban", subject: "go/a", target: "go/c/deep (transitive)", want: "imports go/c/deep"},
		{name: "test import passes a production ban", subject: "go/a", target: "go/c"},
		{name: "tests ban", subject: "go/a", target: "go/c (tests)", want: "go/a/a_test.go:3"},
		{name: "testonly ignores production", subject: "go/a", target: "go/b (testonly)"},
		{name: "tree target", subject: "go/b", target: "go/c/...", want: "imports go/c/deep"},
		{name: "excluded tree", subject: "go/b", target: "go/c/...!go/c/deep"},
		{name: "external tree", subject: "go/c/deep", target: "ext:example.org/vendor", want: "ext:example.org/vendor/sdk/v2"},
		{name: "below only", subject: "go/c/deep", target: "ext:example.org/vendor/sdk/v2/+"},
		{name: "stdlib", subject: "go/c", target: "std:net/http", want: "std:net/http"},
		{name: "nonstd skips stdlib", subject: "go/c", target: "nonstd"},
		{name: "any", subject: "go/c", target: "any", want: "std:net/http"},
		{name: "repo skips external", subject: "go/c/deep", target: "repo"},
		{name: "subject tree", subject: "go/...!go/a!go/b!go/c!go/c/deep!go/d", target: "go/b", want: "names no package"},
		{name: "missing subject", subject: "go/zz", target: "go/b", want: "names no package"},
		{name: "missing target", subject: "go/a", target: "go/zz", want: "names a missing package"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			found, _ := repo.violations(ban{subject: tt.subject, target: tt.target})
			got := strings.Join(found, "\n")
			if tt.want == "" && got != "" {
				t.Fatalf("violations = %q, want none", got)
			}
			if !strings.Contains(got, tt.want) {
				t.Fatalf("violations = %q, want it to contain %q", got, tt.want)
			}
		})
	}
}

func TestParseBans(t *testing.T) {
	t.Parallel()
	ledger := "# header\n" +
		row("import", "k1", "go/a", "go/b", "gotest:go/internal/invariants.TestImportBans", "") +
		row("import", "k2", "go/b", "go/a", "compiler-cycle", "") +
		row("import", "k3", "go/a", "go/c (tests)", "depguard:some-rule", "") +
		row("import", "k4", "go/a", "go/d", "depguard:some-rule", "file-scoped ban; exempt: a.go b.go") +
		row("import", "k5", "go/a", "-", "not-a-ban", "quoted") +
		row("import", "k6", "go/a", "go/gone", "gone", "target package absent") +
		row("cluster", "k7", "5 files", "-", "compiler-cycle", "") +
		row("member", "k8", "go/e", "-", "gate:agents-invariants", "")
	parsed, err := parseLedger(ledger)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, b := range parsed.bans {
		got = append(got, b.id)
	}
	if want := "k1 k2 k3"; strings.Join(got, " ") != want {
		t.Fatalf("ban ids = %v, want %s", got, want)
	}
	if len(parsed.members["k8"]) != 1 || parsed.members["k8"][0] != "go/e" {
		t.Fatalf("members = %v", parsed.members)
	}
	if len(parsed.gone) != 1 || parsed.gone[0].target != "go/gone" {
		t.Fatalf("gone = %v", parsed.gone)
	}
	if len(parsed.depguard) != 2 || parsed.depguard[0].fileScoped || !parsed.depguard[1].fileScoped {
		t.Fatalf("depguard = %v", parsed.depguard)
	}
	if _, err := parseLedger("import\tshort\n"); err == nil {
		t.Fatal("a short row parsed without error")
	}
}

func row(kind, id, subject, target, disposition, detail string) string {
	return strings.Join([]string{kind, id, "go/a/AGENTS.md", "1", subject, target, "clean", "clean", disposition, detail, "text"}, "\t") + "\n"
}
