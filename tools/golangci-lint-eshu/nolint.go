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
	nolintDirective = regexp.MustCompile(`^//\s*nolint(?:[:\s/]|$)`)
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
// reference, keyed by the enclosing function (of the suppressed
// code), its normalized linter list, and a hash of the full
// normalized source span of the statement it suppresses (see
// identity.go). The suppressed code is the code before a trailing
// directive, or the following code line for a standalone one; its
// statement may start on an earlier line.
func nolintHits(fset *token.FileSet, f *ast.File, src []byte) []hit {
	lines := sourceLines(src)
	ranges := funcRanges(f)
	spans := statementSpans(f)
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
				id:  nolintIdentity(fset, f, src, lines, ranges, spans, c),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].pos < out[j].pos })
	return disambiguate(out)
}

// nolintIdentity builds one directive's identity. The enclosing
// function and statement are taken at the suppressed code's
// anchor, not at the comment: a directive trailing `func A() {}`
// sits outside the declaration's span, while its anchor (the
// suppressed line's first token) sits inside it.
func nolintIdentity(fset *token.FileSet, f *ast.File, src []byte, lines []string, ranges []rangeName, spans []spanRange, c *ast.Comment) string {
	line, fallback := suppressedLineInfo(lines, fset, c)
	funcPos := c.Pos()
	text := ""
	if anchor, ok := lineAnchor(fset, f, lines, line); ok {
		funcPos = anchor
		text = enclosingSpanText(fset, src, spans, anchor)
	}
	if text == "" {
		// No statement or declaration encloses the suppressed
		// code (a directive above the package clause, a closing
		// brace, end of file); hash the suppressed line itself.
		text = fallback
	}
	return enclosingFunc(ranges, funcPos) + ":" + nolintLinters(c.Text) + ":" + hashText(text)
}

// lineAnchor returns the position of the first non-whitespace
// byte of the 1-based source line, so span lookups land on the
// line's first token rather than its indentation.
func lineAnchor(fset *token.FileSet, f *ast.File, lines []string, line int) (token.Pos, bool) {
	tf := fset.File(f.Pos())
	if tf == nil || line < 1 || line > tf.LineCount() {
		return token.NoPos, false
	}
	text := lineText(lines, line)
	idx := 0
	for idx < len(text) && (text[idx] == ' ' || text[idx] == '\t' || text[idx] == '\r') {
		idx++
	}
	if idx == len(text) {
		return token.NoPos, false
	}
	return tf.LineStart(line) + token.Pos(idx), true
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

// suppressedLineInfo returns the 1-based line of the code a
// directive applies to plus that code's text (the identity's
// fallback when no statement span encloses it): the code preceding
// a trailing directive on its own line, else the next non-blank,
// non-comment-only line. Falls back to the directive text itself
// at end of file.
func suppressedLineInfo(lines []string, fset *token.FileSet, c *ast.Comment) (int, string) {
	line := fset.Position(c.Pos()).Line
	text := lineText(lines, line)
	if i := strings.Index(text, "//nolint"); i >= 0 && strings.TrimSpace(text[:i]) != "" {
		return line, text[:i]
	}
	for next := line + 1; next <= len(lines); next++ {
		candidate := strings.TrimSpace(lineText(lines, next))
		if candidate == "" || strings.HasPrefix(candidate, "//") {
			continue
		}
		return next, lineText(lines, next)
	}
	return line, c.Text
}
