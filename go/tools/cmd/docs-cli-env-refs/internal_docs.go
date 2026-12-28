// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"fmt"
	"os"
)

const (
	// internalPinnedSkippedEshuLines pins the exact number of logical lines
	// under docs/internal invoking `eshu` outside the supported segment
	// grammar. Currently 1: the backgrounded
	// `ESHU_PPROF_ADDR=… eshu graph start ... 2>&1 &` example in
	// docs/internal/testing/profiling-and-concurrency.md.
	internalPinnedSkippedEshuLines = 1

	// internalMinAttributedEshuSegments is the coverage floor under the
	// attributed Eshu command segments in docs/internal (currently 15 segments;
	// 12 is four fifths, matching the public floor ratio).
	internalMinAttributedEshuSegments = 12
)

// checkInternalDocs verifies CLI command and flag references in docs/internal
// against the live Eshu CLI with zero baseline debt allowed. Environment
// variables under docs/internal are intentionally excluded from production
// envregistry checking because internal pages document test-harness,
// remote-E2E (ESHU_REMOTE_E2E_*), and live-smoke (ESHU_*_LIVE) knobs outside
// envregistry scope.
func checkInternalDocs(
	root string,
	knownFlags map[string]map[string]struct{},
	pinnedSkipped int,
	minAttributed int,
) error {
	refs, counts, err := scanDocs(root)
	if err != nil {
		return fmt.Errorf("internal docs: %w", err)
	}
	fmt.Fprintf(
		os.Stderr,
		"docs-cli-env-refs (internal): %d Eshu command segment(s) attributed, %d Eshu command line(s) skipped as unsupported shell forms\n",
		counts.AttributedSegments, counts.SkippedLines,
	)
	if err := validateScanCoverage(counts, pinnedSkipped, minAttributed); err != nil {
		return fmt.Errorf("internal docs: %w", err)
	}
	flagRefs := make([]reference, 0, len(refs))
	for _, ref := range refs {
		if ref.Kind == referenceKindFlag {
			flagRefs = append(flagRefs, ref)
		}
	}
	unresolved := unresolvedReferences(flagRefs, knownFlags)
	if len(unresolved) > 0 {
		for _, ref := range unresolved {
			fmt.Fprintf(os.Stderr, "docs-cli-env-refs: internal/%s cites unknown %s %s%s\n", ref.Document, ref.Kind, ref.Value, referenceScope(ref))
		}
		return fmt.Errorf("%d internal documentation CLI reference(s) are not registered", len(unresolved))
	}
	fmt.Fprintf(os.Stderr, "docs-cli-env-refs (internal): OK: %d CLI flag reference(s) checked\n", len(flagRefs))
	return nil
}
