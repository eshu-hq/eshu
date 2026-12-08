// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"go/token"
	"regexp"
	"sort"
	"strings"

	"golang.org/x/tools/go/analysis"
)

// NolintAnalyzer requires every //nolint directive to cite a
// tracking issue as #<number> (#12384), so a suppression carries the
// follow-up that will retire it. nolintlint already requires named
// linters and an explanation; this adds the issue reference.
// Pre-existing directives are ratcheted in baseline_nolint.txt.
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
	byFile := map[string][]token.Pos{}
	for _, f := range pass.Files {
		path := pass.Fset.Position(f.Pos()).Filename
		// Test files are checked too: a suppression in a test needs
		// the same retirement path as one in production code.
		if inTestdata(path) || strings.Contains(path, "/vendor/") {
			continue
		}
		key := baselineKey(path)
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
				byFile[key] = append(byFile[key], c.Pos())
			}
		}
	}
	for key, hits := range byFile {
		sort.Slice(hits, func(i, j int) bool { return hits[i] < hits[j] })
		for _, pos := range hits[excess(baselineNolint[key], len(hits)):] {
			pass.Report(analysis.Diagnostic{Pos: pos, Message: "//nolint directive must cite an issue " +
				"reference like #1234 after the explanation (file one if none exists) so the suppression has a retirement path"})
		}
	}
	return nil, nil
}
