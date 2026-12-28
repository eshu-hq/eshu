// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"strings"
	"testing"
)

// sampleDiff is built line by line so no source line starts with diff or hunk
// syntax, which the no-diff-fragments gate treats as corruption.
var sampleDiff = strings.Join([]string{
	"diff --git a/go/a.go b/go/a.go",
	"--- a/go/a.go",
	"+++ b/go/a.go",
	"@@ -3,0 +4,2 @@ func x() {}",
	"+// Foo ...",
	"+func Foo() {}",
	"@@ -10 +13 @@ func y() {}",
	"-old",
	"+new",
	"diff --git a/go/gone.go b/go/gone.go",
	"--- a/go/gone.go",
	"+++ /dev/null",
	"@@ -1,2 +0,0 @@",
	"-package p",
	"-x",
	"diff --git a/go/new.go b/go/new.go",
	"--- /dev/null",
	"+++ b/go/new.go",
	"@@ -0,0 +1,3 @@",
	"+package p",
	"+",
	"+func New() {}",
}, "\n") + "\n"

func TestParseAddedLines(t *testing.T) {
	t.Parallel()
	got := parseAddedLines(sampleDiff)
	for _, tc := range []struct {
		file string
		line int
		want bool
	}{
		{"go/a.go", 4, true},
		{"go/a.go", 5, true},
		{"go/a.go", 6, false},
		{"go/a.go", 13, true},
		{"go/a.go", 12, false},
		{"go/new.go", 1, true},
		{"go/new.go", 3, true},
		{"go/new.go", 4, false},
		{"go/gone.go", 1, false},
	} {
		if g := got[tc.file][tc.line]; g != tc.want {
			t.Errorf("added[%s][%d] = %v, want %v", tc.file, tc.line, g, tc.want)
		}
	}
	if _, ok := got["go/gone.go"]; ok {
		t.Errorf("a deleted file must not appear in the added-line map")
	}
}

func TestParseAddedLinesPathForms(t *testing.T) {
	t.Parallel()
	hunk := "@@ -0,0 +1 @@"
	for _, tc := range []struct {
		name string
		diff string
		file string
	}{
		{"space gets a trailing tab", "diff --git a/a b.go b/a b.go\n--- a/a b.go\t\n+++ b/a b.go\t\n" + hunk + "\n+x\n", "a b.go"},
		{"quoted path is unquoted", "diff --git a/t.go b/t.go\n--- a/t.go\n+++ \"b/a\\tb.go\"\n" + hunk + "\n+x\n", "a\tb.go"},
		{"quoted octal bytes", "diff --git a/x b/x\n--- a/x\n+++ \"b/\\303\\251.go\"\n" + hunk + "\n+x\n", "é.go"},
	} {
		got := parseAddedLines(tc.diff)
		if !got[tc.file][1] {
			t.Errorf("%s: added = %v, want line 1 of %q", tc.name, got, tc.file)
		}
	}
}

func TestParseAddedLinesIgnoresHeaderLookalikes(t *testing.T) {
	t.Parallel()
	// A "+++ " line outside a file header is hunk content, never a file name,
	// and a file with a name the b/ prefix does not explain contributes nothing.
	diff := strings.Join([]string{
		"diff --git a/go/a.go b/go/a.go",
		"--- a/go/a.go",
		"+++ b/go/a.go",
		"@@ -1,0 +2 @@",
		"+++ b/go/evil.go",
		"@@ -5,0 +6 @@",
		"+y",
		"diff --git a/w.go b/w.go",
		"--- w/w.go",
		"+++ w/w.go",
		"@@ -1,0 +2 @@",
		"+z",
	}, "\n") + "\n"
	got := parseAddedLines(diff)
	if _, ok := got["go/evil.go"]; ok {
		t.Errorf("a +++ line inside a hunk must not start a file: %v", got)
	}
	if !got["go/a.go"][2] || !got["go/a.go"][6] {
		t.Errorf("go/a.go lines 2 and 6 should both be added: %v", got)
	}
	if len(got) != 1 {
		t.Errorf("a path without the b/ prefix must be dropped, got %v", got)
	}
}
