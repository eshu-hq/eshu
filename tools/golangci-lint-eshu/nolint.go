// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"go/ast"
	"go/token"
	"os"
	"regexp"
	"sort"
	"strings"

	"golang.org/x/tools/go/analysis"
)

// NolintAnalyzer requires every //nolint directive to cite a
// tracking issue as #<number> (#12384), so a suppression carries
// the follow-up that will retire it. nolintlint already requires
// named linters and an explanation; this adds the issue reference.
// Pre-existing directives are identity-ratcheted in
// baseline_nolint.txt.
var NolintAnalyzer = &analysis.Analyzer{
	Name: "eshunolint",
	Doc:  "reports //nolint directives that do not cite a #<issue> reference",
	Run:  runNolint,
}

var (
	nolintDirective = regexp.MustCompile(`^//nolint(:|[\s]|$)`)
	issueReference  = regexp.MustCompile(`#[0-9]+`)
)

func runNolint(pass *analysis.Pass) (any, error) {
	for _, f := range pass.Files {
		path := pass.Fset.Position(f.Pos()).Filename
		// Test files are checked too: a suppression in a test
		// needs the same retirement path as one in production.
		if inTestdata(path) || strings.Contains(path, "/vendor/") {
			continue
		}
		src, _ := os.ReadFile(path)
		allowed := baselineNolintIDs[baselineKey(path)]
		for _, h := range nolintHits(pass.Fset, f, src) {
			if !allowed[h.id] {
				pass.Report(analysis.Diagnostic{Pos: h.pos, Message: "//nolint directive must cite an issue " +
					"reference like #1234 after the explanation (file one if none exists) so the suppression has a retirement path"})
			}
		}
	}
	return nil, nil
}

// nolintHits returns every //nolint directive without an issue
// reference, keyed by its normalized linter list plus a hash of
// the code line it suppresses (the code before a trailing
// directive, or the following code line for a standalone one).
func nolintHits(fset *token.FileSet, f *ast.File, src []byte) []hit {
	lines := sourceLines(src)
	var out []hit
	for _, group := range f.Comments {
		for _, c := range group.List {
			// Explanations after the directive may mention the
			// word nolint in prose; only a directive at the
			// start of the comment counts.
			if !nolintDirective.MatchString(c.Text) {
				continue
			}
			if issueReference.MatchString(c.Text) {
				continue
			}
			out = append(out, hit{
				pos: c.Pos(),
				id:  nolintLinters(c.Text) + ":" + hashLine(suppressedLine(lines, fset, c)),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].pos < out[j].pos })
	return disambiguate(out)
}

// nolintLinters extracts the sorted, normalized linter list from a
// directive ("errcheck,gosec"), or "*" for a bare //nolint.
func nolintLinters(text string) string {
	rest := strings.TrimPrefix(text, "//nolint")
	if !strings.HasPrefix(rest, ":") {
		return "*"
	}
	list := rest[1:]
	if i := strings.IndexAny(list, " \t"); i >= 0 {
		list = list[:i]
	}
	parts := strings.Split(list, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

// suppressedLine returns the code text a directive applies to: the
// code preceding a trailing directive on its own line, else the
// next non-blank, non-comment-only line. Falls back to the
// directive text itself at end of file.
func suppressedLine(lines []string, fset *token.FileSet, c *ast.Comment) string {
	line := fset.Position(c.Pos()).Line
	text := lineText(lines, line)
	if i := strings.Index(text, "//nolint"); i >= 0 && strings.TrimSpace(text[:i]) != "" {
		return text[:i]
	}
	for next := line + 1; next <= len(lines); next++ {
		candidate := strings.TrimSpace(lineText(lines, next))
		if candidate == "" || strings.HasPrefix(candidate, "//") {
			continue
		}
		return lineText(lines, next)
	}
	return c.Text
}
