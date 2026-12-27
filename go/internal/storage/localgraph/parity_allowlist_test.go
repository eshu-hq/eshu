// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"slices"
	"strings"
	"testing"
)

func TestParityProvenAllowlistContractPureGo(t *testing.T) {
	t.Parallel()

	proven := ParityProvenTreeSitterLanguages()
	if !slices.IsSorted(proven) {
		t.Fatalf("ParityProvenTreeSitterLanguages() not sorted: %v", proven)
	}
	if len(proven) == 0 {
		t.Fatal("ParityProvenTreeSitterLanguages() must not be empty")
	}

	// Defensive copy check.
	orig := proven[0]
	proven[0] = "corrupted"
	if got := ParityProvenTreeSitterLanguages()[0]; got != orig {
		t.Fatalf("allowlist slice was aliased: got %q want %q", got, orig)
	}

	for _, lang := range ParityProvenTreeSitterLanguages() {
		if !IsTreeSitterParityProven(lang) {
			t.Errorf("IsTreeSitterParityProven(%q) = false, want true", lang)
		}
		if !IsTreeSitterParityProven(" " + strings.ToUpper(lang) + " ") {
			t.Errorf("IsTreeSitterParityProven(%q padded/upper) = false, want true", lang)
		}
	}

	wantAllTwelve := []string{"c", "cpp", "csharp", "java", "javascript", "kotlin", "php", "python", "ruby", "rust", "swift", "typescript"}
	if got := ParityProvenTreeSitterLanguages(); !slices.Equal(got, wantAllTwelve) {
		t.Fatalf("ParityProvenTreeSitterLanguages() = %v, want %v", got, wantAllTwelve)
	}

	for _, excluded := range []string{"", "go", "scala", "dart", "unknown"} {
		if IsTreeSitterParityProven(excluded) {
			t.Errorf("IsTreeSitterParityProven(%q) = true, want false", excluded)
		}
	}
}
