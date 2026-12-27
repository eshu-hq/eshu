// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraphquery

import (
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/localgraph"
)

func TestParseUnifiedDiff(t *testing.T) {
	raw := strings.Join([]string{
		"diff --git a/pkg/b.go b/pkg/b.go",
		"index 1111111..2222222 100644",
		"--- a/pkg/b.go",
		"+++ b/pkg/b.go",
		"@@ -10,0 +11,3 @@ func Alpha() {",
		"+line1",
		"+line2",
		"+line3",
		"@@ -20,2 +23,0 @@ func Beta() {",
		"-old1",
		"-old2",
		"@@ -40 +41 @@ func Gamma() {",
		"-old",
		"+new",
		"diff --git a/pkg/a_new.go b/pkg/a_new.go",
		"new file mode 100644",
		"index 0000000..3333333",
		"--- /dev/null",
		"+++ b/pkg/a_new.go",
		"@@ -0,0 +1,5 @@",
		"+package pkg",
		"diff --git a/pkg/c_del.go b/pkg/c_del.go",
		"deleted file mode 100644",
		"index 4444444..0000000",
		"--- a/pkg/c_del.go",
		"+++ /dev/null",
		"@@ -5,4 +0,0 @@",
		"-gone",
		`diff --git "a/pkg/with space.go" "b/pkg/renamed space.go"`,
		"similarity index 90%",
		`rename from "pkg/with space.go"`,
		`rename to "pkg/renamed space.go"`,
		`--- "a/pkg/with space.go"`,
		`+++ "b/pkg/renamed space.go"`,
		"@@ -1,2 +1,2 @@",
		"-a",
		"+b",
	}, "\n") + "\n"

	got := ParseUnifiedDiff([]byte(raw))
	want := []ChangedFile{
		{
			Path:   "pkg/a_new.go",
			Status: "added",
			Ranges: []localgraph.LineRange{{Start: 1, End: 5}},
		},
		{
			Path:   "pkg/b.go",
			Status: "modified",
			Ranges: []localgraph.LineRange{
				{Start: 11, End: 13},
				{Start: 23, End: 23},
				{Start: 41, End: 41},
			},
		},
		{
			Path:   "pkg/c_del.go",
			Status: "deleted",
			Ranges: []localgraph.LineRange{{Start: 5, End: 8}},
		},
		{
			Path:   "pkg/renamed space.go",
			Status: "renamed",
			Ranges: []localgraph.LineRange{{Start: 1, End: 2}},
		},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseUnifiedDiff mismatch:\ngot:  %+v\nwant: %+v", got, want)
	}
}

func TestParseUnifiedDiffMergesAdjacentRanges(t *testing.T) {
	raw := strings.Join([]string{
		"diff --git a/x.go b/x.go",
		"--- a/x.go",
		"+++ b/x.go",
		"@@ -1,1 +5,2 @@",
		"@@ -1,1 +7,2 @@",
		"@@ -1,1 +6,1 @@",
	}, "\n") + "\n"
	got := ParseUnifiedDiff([]byte(raw))
	if len(got) != 1 {
		t.Fatalf("len = %d, want 1", len(got))
	}
	wantRanges := []localgraph.LineRange{{Start: 5, End: 8}}
	if !reflect.DeepEqual(got[0].Ranges, wantRanges) {
		t.Fatalf("ranges = %+v, want %+v", got[0].Ranges, wantRanges)
	}
}

func TestParsePorcelainUntracked(t *testing.T) {
	raw := " M pkg/mod.go\n?? pkg/new_file.go\n?? \"pkg/space file.go\"\n?? tmpdir/\n"
	got := ParsePorcelainUntracked([]byte(raw))
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2: %+v", len(got), got)
	}
	if got[0].Path != "pkg/new_file.go" || got[0].Status != "untracked" {
		t.Errorf("got[0] = %+v", got[0])
	}
	if got[1].Path != "pkg/space file.go" || got[1].Status != "untracked" {
		t.Errorf("got[1] = %+v", got[1])
	}
}

func TestValidateBaseRefRejectsOptionInjection(t *testing.T) {
	badRefs := []string{"--output=/tmp/x", "-n", "HEAD --cached", "main\nfoo"}
	for _, ref := range badRefs {
		if err := validateBaseRef(ref); err == nil {
			t.Errorf("expected error for base_ref %q", ref)
		}
	}
	goodRefs := []string{"", "HEAD", "HEAD~1", "origin/main", "v1.2.3"}
	for _, ref := range goodRefs {
		if err := validateBaseRef(ref); err != nil {
			t.Errorf("unexpected error for base_ref %q: %v", ref, err)
		}
	}
}
