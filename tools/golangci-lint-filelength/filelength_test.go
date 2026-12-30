// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Tests for the filelength custom linter. The tests exercise the
// `skip` predicate and the `countLines` helper directly (so they
// run in the normal `go test` flow without needing the
// `-buildmode=plugin` build) and then verify the public `New`
// constructor returns the expected single analyzer.
package main

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/tools/go/analysis"
)

func TestNewReturnsExpectedAnalyzer(t *testing.T) {
	analyzers, err := New(nil)
	if err != nil {
		t.Fatalf("New(nil) returned error: %v", err)
	}
	if len(analyzers) != 1 {
		t.Fatalf("New returned %d analyzers, want 1", len(analyzers))
	}
	if got, want := analyzers[0].Name, "filelength"; got != want {
		t.Fatalf("analyzer name = %q, want %q", got, want)
	}
	if analyzers[0].Doc == "" {
		t.Fatal("analyzer Doc must not be empty; golangci-lint uses it for --help output")
	}
}

func TestSkip(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{path: "go/internal/foo/foo.go", want: false},
		{path: "go/internal/foo/foo_test.go", want: true},
		{path: "go/internal/foo/testdata/case.go", want: true},
		{path: "go/internal/foo/vendor/lib/lib.go", want: true},
		{path: "go/internal/foo/generated/x.go", want: true},
	}
	for _, c := range cases {
		t.Run(c.path, func(t *testing.T) {
			if got := skip(c.path); got != c.want {
				t.Fatalf("skip(%q) = %v, want %v", c.path, got, c.want)
			}
		})
	}
}

func TestCountLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "lines.go")

	const want = 1234
	var b strings.Builder
	for i := 0; i < want; i++ {
		b.WriteString("package x\n")
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	got, err := countLines(path)
	if err != nil {
		t.Fatalf("countLines: %v", err)
	}
	if got != want {
		t.Fatalf("countLines = %d, want %d", got, want)
	}
}

// linesContent returns a parseable Go source body with exactly lines
// physical lines: a package clause plus comment filler.
func linesContent(lines int) string {
	var b strings.Builder
	b.WriteString("package fixture\n")
	for i := 1; i < lines; i++ {
		b.WriteString("// filler\n")
	}
	return b.String()
}

// runBashFilecap runs scripts/dev/precommit-go.sh filecap on a
// repo-relative path and returns its exit code and combined output.
func runBashFilecap(t *testing.T, repoRoot, rel string) (int, string) {
	t.Helper()
	script := filepath.Join(repoRoot, "scripts", "dev", "precommit-go.sh")
	cmd := exec.Command("bash", script, "filecap", rel)
	cmd.Dir = repoRoot
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0, string(out)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("run bash filecap %q: %v (output: %s)", rel, err, out)
	}
	return exitErr.ExitCode(), string(out)
}

// TestCapValueParityWithBashMirror verifies maxFileLines matches the
// executable threshold in scripts/lib/precommit-go-filecap.sh (Arbiter
// Ruling 2 condition 3), so the Go plugin and bash mirror cannot drift.
// The regex is anchored to the real `if (( lines > N )); then` line in
// filecap_check_file, not the prose comment that also mentions the cap.
// It then executes the bash mirror on files at and over the cap to prove
// the executable line, not a comment, carries the same value.
func TestCapValueParityWithBashMirror(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	body, err := os.ReadFile(filepath.Join(repoRoot, "scripts", "lib", "precommit-go-filecap.sh"))
	if err != nil {
		t.Fatalf("read bash mirror: %v", err)
	}
	re := regexp.MustCompile(`(?m)^[ \t]*if \(\( lines > (\d+) \)\); then`)
	matches := re.FindAllSubmatch(body, -1)
	if len(matches) != 1 {
		t.Fatalf("bash mirror executable cap lines = %d, want exactly 1", len(matches))
	}
	bashCap, err := strconv.Atoi(string(matches[0][1]))
	if err != nil {
		t.Fatalf("parse bash cap %q: %v", matches[0][1], err)
	}
	if bashCap != maxFileLines {
		t.Fatalf("cap drift: plugin maxFileLines=%d bash=%d", maxFileLines, bashCap)
	}
	if maxFileLines != 800 {
		t.Fatalf("maxFileLines = %d, want 800", maxFileLines)
	}

	// Execute the bash mirror. filecap_check_file resolves files under
	// repo_root (git toplevel), so the fixtures must live inside the
	// repo; the temp dir is removed on test exit.
	tmpDir, err := os.MkdirTemp(repoRoot, ".filecap-parity-*")
	if err != nil {
		t.Fatalf("create in-repo temp dir: %v", err)
	}
	defer func() {
		if err := os.RemoveAll(tmpDir); err != nil {
			t.Errorf("remove in-repo temp dir: %v", err)
		}
	}()
	for _, c := range []struct {
		name  string
		lines int
		want  int
	}{
		{"atcap.go", maxFileLines, 0},
		{"overcap.go", maxFileLines + 1, 1},
	} {
		abs := filepath.Join(tmpDir, c.name)
		if err := os.WriteFile(abs, []byte(linesContent(c.lines)), 0o600); err != nil {
			t.Fatalf("write %s: %v", c.name, err)
		}
		rel, err := filepath.Rel(repoRoot, abs)
		if err != nil {
			t.Fatalf("relativize %s: %v", abs, err)
		}
		got, out := runBashFilecap(t, repoRoot, rel)
		if got != c.want {
			t.Errorf("bash filecap %s (%d lines) rc=%d, want %d (output: %s)", rel, c.lines, got, c.want, out)
		}
	}
}

// TestCapBoundary exercises Analyzer.Run end to end: files at or under
// the cap and _test.go files produce no diagnostics, and a production
// file over the cap reports exactly one diagnostic naming the cap.
func TestCapBoundary(t *testing.T) {
	for _, c := range []struct {
		name    string
		file    string
		lines   int
		wantMsg string
	}{
		{"500 lines", "fixture.go", 500, ""},
		{"501 lines", "fixture.go", 501, ""},
		{"600 lines", "fixture.go", 600, ""},
		{"800 lines", "fixture.go", 800, ""},
		{"801 lines", "fixture.go", 801, "file exceeds 800-line cap (801 lines)"},
		{"801-line test file", "fixture_test.go", 801, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := linesContent(c.lines)
			path := filepath.Join(t.TempDir(), c.file)
			if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
				t.Fatalf("write fixture: %v", err)
			}
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, path, src, 0)
			if err != nil {
				t.Fatalf("parse fixture: %v", err)
			}
			var diags []analysis.Diagnostic
			pass := &analysis.Pass{
				Fset:  fset,
				Files: []*ast.File{f},
				Report: func(d analysis.Diagnostic) {
					diags = append(diags, d)
				},
			}
			if _, err := Analyzer.Run(pass); err != nil {
				t.Fatalf("Analyzer.Run: %v", err)
			}
			if c.wantMsg == "" {
				if len(diags) != 0 {
					t.Fatalf("Analyzer.Run diagnostics = %v, want none", diags)
				}
				return
			}
			if len(diags) != 1 {
				t.Fatalf("Analyzer.Run diagnostics = %v, want exactly 1", diags)
			}
			if diags[0].Message != c.wantMsg {
				t.Fatalf("diagnostic = %q, want %q", diags[0].Message, c.wantMsg)
			}
		})
	}
}

func TestCountLinesMissing(t *testing.T) {
	_, err := countLines(filepath.Join(t.TempDir(), "does-not-exist.go"))
	if err == nil {
		t.Fatal("countLines on missing file returned nil error")
	}
}
