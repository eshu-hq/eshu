// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package recordpseudo

import (
	"reflect"
	"testing"
)

// TestFillReportSortsPathsAndTypes pins the Wave 2 migration of fillReport
// from the hand-rolled sortedKeys helper to slices.Sorted(maps.Keys(...)):
// unlisted ARN types, opaque paths, and unclassified paths must be reported
// in ascending order regardless of map iteration order, with matching totals.
func TestFillReportSortsPathsAndTypes(t *testing.T) {
	t.Parallel()

	s := &Source{
		dict: &dictionary{
			entries:          map[string]entry{"word": {pseudonym: "pseudo-1"}},
			learned:          map[Class]int{},
			unlistedARNTypes: map[string]int{"zeta:svc": 2, "alpha:svc": 1},
		},
		walker: &walker{
			opaque:       map[string]int{"z.path": 1, "a.path": 1},
			unclassified: map[string]int{"m.path": 1},
		},
		report: &Report{Learned: map[Class]int{}, Produced: Set{}},
	}

	s.fillReport(3)

	if want := []string{"alpha:svc", "zeta:svc"}; !reflect.DeepEqual(s.report.UnlistedARNTypes, want) {
		t.Fatalf("UnlistedARNTypes = %q, want %q", s.report.UnlistedARNTypes, want)
	}
	if s.report.UnlistedARNTypeCount != 3 {
		t.Fatalf("UnlistedARNTypeCount = %d, want 3", s.report.UnlistedARNTypeCount)
	}
	if want := []string{"a.path", "z.path"}; !reflect.DeepEqual(s.report.OpaquePaths, want) {
		t.Fatalf("OpaquePaths = %q, want %q", s.report.OpaquePaths, want)
	}
	if want := []string{"m.path"}; !reflect.DeepEqual(s.report.UnclassifiedPaths, want) {
		t.Fatalf("UnclassifiedPaths = %q, want %q", s.report.UnclassifiedPaths, want)
	}
	if s.report.Scopes != 3 {
		t.Fatalf("Scopes = %d, want 3", s.report.Scopes)
	}
	if !s.report.Produced.Has("pseudo-1") {
		t.Fatalf("Produced = %v, want it to contain the learned pseudonym", s.report.Produced)
	}
}
