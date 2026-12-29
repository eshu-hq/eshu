// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Command doc-comment-lint is documented in doc.go.
package main

import (
	"flag"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run implements the CLI so tests can drive it without a process. It returns
// 0 when no touched exported declaration has a placeholder doc comment, 1 when
// one does, and 2 for a usage or environment error.
func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("doc-comment-lint", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("root", ".", "repository root (the git top-level directory)")
	base := fs.String("base", "", "git revision to diff against; only lines changed since it are checked (required)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *base == "" {
		_, _ = fmt.Fprintln(stderr, "doc-comment-lint: -base is required")
		return 2
	}
	// git would read a base starting with "-" as an option (--output writes a
	// file), so a revision must not look like one.
	if strings.HasPrefix(*base, "-") {
		_, _ = fmt.Fprintf(stderr, "doc-comment-lint: -base %q is not a revision\n", *base)
		return 2
	}
	added, err := changedLines(*root, *base)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "doc-comment-lint: %v\n", err)
		return 2
	}
	var findings []finding
	files := make([]string, 0, len(added))
	for f := range added {
		files = append(files, f)
	}
	sort.Strings(files)
	for _, rel := range files {
		if !lintable(rel) {
			continue
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, filepath.Join(*root, rel), nil, parser.ParseComments)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "doc-comment-lint: parse %s: %v\n", rel, err)
			return 2
		}
		if generated(file) {
			continue
		}
		lines := added[rel]
		for _, f := range checkFile(fset, file, func(l int) bool { return lines[l] }) {
			f.File = rel
			findings = append(findings, f)
		}
	}
	for _, f := range findings {
		_, _ = fmt.Fprintln(stdout, f)
	}
	if len(findings) > 0 {
		_, _ = fmt.Fprintf(stdout, "doc-comment-lint: %d placeholder doc comment(s) on new or changed exported declarations; write a sentence that says what it does\n", len(findings))
		return 1
	}
	return 0
}

// changedLines returns the added line numbers per Go file since base,
// treating an untracked Go file as wholly added.
//
// The diff is read with fixed a/ and b/ prefixes and unquoted paths so the
// user's diff.mnemonicPrefix, diff.noprefix and core.quotePath settings cannot
// change how file names parse.
func changedLines(root, base string) (map[string]map[int]bool, error) {
	diff, err := git(root, "-c", "core.quotePath=false", "diff", "-U0", "--no-color", "--no-ext-diff",
		"--src-prefix=a/", "--dst-prefix=b/", base, "--", "*.go")
	if err != nil {
		return nil, err
	}
	added := parseAddedLines(diff)
	untracked, err := git(root, "ls-files", "-z", "--others", "--exclude-standard", "--", "*.go")
	if err != nil {
		return nil, err
	}
	rootFS, err := os.OpenRoot(root)
	if err != nil {
		return nil, fmt.Errorf("open root %s: %w", root, err)
	}
	defer func() { _ = rootFS.Close() }()
	for _, rel := range strings.Split(untracked, "\x00") {
		if rel == "" {
			continue
		}
		data, err := rootFS.ReadFile(rel)
		if err != nil {
			return nil, fmt.Errorf("read untracked %s: %w", rel, err)
		}
		all := map[int]bool{}
		for l := 1; l <= strings.Count(string(data), "\n")+1; l++ {
			all[l] = true
		}
		added[rel] = all
	}
	return added, nil
}

// git runs git in root and returns stdout.
func git(root string, args ...string) (string, error) {
	// #nosec G204 -- the executable is the literal "git"; args are internal
	// literals plus -base, an operator-provided revision that run refuses when
	// it starts with "-", so it cannot act as a git option.
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return string(out), nil
}

// lintable reports whether rel is a Go source file the rule covers: not a
// test file and not under a testdata directory.
func lintable(rel string) bool {
	if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") {
		return false
	}
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if part == "testdata" {
			return false
		}
	}
	return true
}
