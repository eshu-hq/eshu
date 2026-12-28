// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package lanes

import (
	"reflect"
	"strings"
	"testing"
)

func TestChoiceLines(t *testing.T) {
	t.Parallel()
	ours := []string{"m1", "m2"}   // main's side
	theirs := []string{"p1", "p2"} // the PR's side
	for _, tc := range []struct {
		name string
		res  []string
		want int
	}{
		{"take main's side", []string{"m1", "m2"}, 0},
		{"take the PR's side: every dropped main line counts", []string{"p1", "p2"}, 2},
		{"keep both, main first", []string{"m1", "m2", "p1", "p2"}, 0},
		{"keep both, PR first", []string{"p1", "p2", "m1", "m2"}, 0},
		{"interleaved lines keep each side's order", []string{"m1", "p1", "m2", "p2"}, 0},
		{"swapped lines within a side count", []string{"m2", "m1"}, 2},
		{"new content counts per line", []string{"m1", "m2", "x", "y", "z"}, 3},
		{"drop a main line, keep the PR side", []string{"m1", "p1", "p2"}, 1},
		{"empty resolution drops main's lines", nil, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := choiceLines(ours, theirs, tc.res)
			if err != nil {
				t.Fatalf("choiceLines: %v", err)
			}
			if got != tc.want {
				t.Fatalf("choiceLines = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestChoiceLinesFailsClosedOnAHugeRegion(t *testing.T) {
	t.Parallel()
	big := strings.Split(strings.Repeat("x\n", 400), "\n")
	if _, err := choiceLines(big, big, big); err == nil {
		t.Fatal("a region too large to measure was accepted")
	}
}

func TestParseMarkersAndPartition(t *testing.T) {
	t.Parallel()
	content := "a\nb\n<<<<<<< ours\nM\n=======\nP\n>>>>>>> theirs\nc\n<<<<<<< ours\nM2\n||||||| base\nB2\n=======\nP2\n>>>>>>> theirs\nd\n"
	mf, err := parseMarkers(content)
	if err != nil {
		t.Fatalf("parseMarkers: %v", err)
	}
	if len(mf.regions) != 2 || !reflect.DeepEqual(mf.regions[1].ours, []string{"M2"}) || !reflect.DeepEqual(mf.regions[1].theirs, []string{"P2"}) {
		t.Fatalf("regions = %+v", mf.regions)
	}
	resolved := strings.Split("a\nb\nM\nP\nc\nM2\nP2\nextra\nd\n", "\n")
	got, err := mf.resolutions(resolved)
	if err != nil {
		t.Fatalf("resolutions: %v", err)
	}
	if !reflect.DeepEqual(got[0], []string{"M", "P"}) || !reflect.DeepEqual(got[1], []string{"M2", "P2", "extra"}) {
		t.Fatalf("resolutions = %q", got)
	}
	// An edit outside a region has no partition.
	if _, err := mf.resolutions(strings.Split("a\nCHANGED\nM\nP\nc\nM2\nd\n", "\n")); err == nil {
		t.Fatal("an edit outside a region was accepted")
	}
}

func TestParseMarkersRejectsBrokenFiles(t *testing.T) {
	t.Parallel()
	for name, content := range map[string]string{
		"no region":    "a\nb\n",
		"unterminated": "a\n<<<<<<< x\nM\n=======\nP\n",
		"nested":       "<<<<<<< x\n<<<<<<< y\n=======\n>>>>>>> y\n=======\n>>>>>>> x\n",
		"binary":       "a\x00b\n<<<<<<< x\nM\n=======\nP\n>>>>>>> y\n",
		"second separator (setext underline on main's side)": "<<<<<<< x\nHeading\n=======\nm3\n=======\nP\n>>>>>>> y\n",
		"separator-like line in plain text":                  "a\n=======\n<<<<<<< x\nM\n=======\nP\n>>>>>>> y\n",
		"end marker in plain text":                           "a\n>>>>>>> y\n<<<<<<< x\nM\n=======\nP\n>>>>>>> y\n",
		"base marker in plain text":                          "||||||| a\n<<<<<<< x\nM\n=======\nP\n>>>>>>> y\n",
		"end marker inside main's side":                      "<<<<<<< x\nM\n>>>>>>> z\n=======\nP\n>>>>>>> y\n",
		"base marker inside the PR side":                     "<<<<<<< x\nM\n=======\nP\n||||||| z\n>>>>>>> y\n",
	} {
		if _, err := parseMarkers(content); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
