// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossplanepath

import "strings"

var excludedDirSegments = map[string]struct{}{
	"testdata":     {},
	"test":         {},
	"tests":        {},
	"example":      {},
	"examples":     {},
	"__fixtures__": {},
}

// IsExcludedPath reports whether relativePath identifies a Crossplane test
// fixture, example manifest, or Kustomize patch file that must be excluded
// from Crossplane entity emission, redrive sweeps, and correlation edges
// (satisfaction.triggerFact still triggers on excluded K8sResource facts so
// prior SATISFIED_BY edges retract).
//
// Backslashes are normalized to forward slashes, surrounding whitespace is
// trimmed, and leading "./" or "/" prefixes are stripped. An empty path
// returns false. Any directory segment (excluding the basename) whose
// lowercase value equals "testdata", "test", "tests", "example",
// "examples", or "__fixtures__" returns true, as does any basename ending
// with "-patch.yaml" or "-patch.yml". Matching is exact per segment, never
// a substring, so "attestations/xrd.yaml" and
// "api-node-ab-test-proxy/xrd.yaml" return false.
func IsExcludedPath(relativePath string) bool {
	normalized := strings.TrimSpace(strings.ReplaceAll(relativePath, `\`, "/"))
	for {
		switch {
		case strings.HasPrefix(normalized, "./"):
			normalized = strings.TrimPrefix(normalized, "./")
		case strings.HasPrefix(normalized, "/"):
			normalized = strings.TrimPrefix(normalized, "/")
		default:
			goto doneStrip
		}
	}
doneStrip:
	if normalized == "" {
		return false
	}

	segments := strings.Split(normalized, "/")
	for i := 0; i < len(segments)-1; i++ {
		if _, excluded := excludedDirSegments[strings.ToLower(segments[i])]; excluded {
			return true
		}
	}

	base := strings.ToLower(segments[len(segments)-1])
	return strings.HasSuffix(base, "-patch.yaml") || strings.HasSuffix(base, "-patch.yml")
}
