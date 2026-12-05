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
