// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"slices"
	"strings"
)

// parityProvenTreeSitterLanguages is the sorted allowlist of non-Go languages
// whose direct go-tree-sitter declaration extraction in localgraph has achieved
// 100% differential parity against Eshu's canonical eshu-parser oracle
// (recorded in testdata/parity/*.golden.json prior to #13355/#13407 retiring
// in-tree go/internal/parser) (issue #13404, C3.8).
var parityProvenTreeSitterLanguages = []string{
	"java",
	"javascript",
	"python",
	"ruby",
	"typescript",
}

// ParityProvenTreeSitterLanguages returns a defensive sorted copy of the
// tree-sitter languages proven by the C3.8 differential parity suite.
func ParityProvenTreeSitterLanguages() []string {
	out := make([]string, len(parityProvenTreeSitterLanguages))
	copy(out, parityProvenTreeSitterLanguages)
	return out
}

// IsTreeSitterParityProven reports whether language is in the C3.8
// differential-parity-proven tree-sitter allowlist.
func IsTreeSitterParityProven(language string) bool {
	norm := strings.ToLower(strings.TrimSpace(language))
	if norm == "" {
		return false
	}
	_, ok := slices.BinarySearch(parityProvenTreeSitterLanguages, norm)
	return ok
}
