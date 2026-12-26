// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ansible

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/parser/shared"
)

// TestExtractRuntimePrefersExplicitPkgVerOverPattern pins the Wave 2 migration
// of extractRuntimeFromPackageName to textutil.FirstNonEmpty: an explicit
// package version wins over the versions captured from the artifact name, and
// a padded explicit version is trimmed before recording.
func TestExtractRuntimePrefersExplicitPkgVerOverPattern(t *testing.T) {
	t.Parallel()

	ev := shared.NewRuntimeEvidence([]byte("ansible"))
	emitter := newRuntimeDepEmitter(&ev)
	extractRuntimeFromPackageName("amazon-corretto-17", "java", "  21  ", 1, emitter)
	if len(ev.Values) != 1 {
		t.Fatalf("recorded %d runtimes, want 1: %+v", len(ev.Values), ev.Values)
	}
	got := ev.Values[0]
	if got.Runtime != "java" || got.Value != "21" || got.Distribution != "corretto" {
		t.Fatalf("recorded %+v, want java 21 corretto", got)
	}

	patterned := shared.NewRuntimeEvidence([]byte("ansible"))
	patternEmitter := newRuntimeDepEmitter(&patterned)
	extractRuntimeFromPackageName("amazon-corretto-17", "java", "", 2, patternEmitter)
	if len(patterned.Values) != 1 {
		t.Fatalf("recorded %d runtimes, want 1: %+v", len(patterned.Values), patterned.Values)
	}
	if got := patterned.Values[0]; got.Value != "17" {
		t.Fatalf("recorded %+v, want the pattern version 17 fallback", got)
	}
}
