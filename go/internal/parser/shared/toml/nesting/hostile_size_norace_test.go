// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build !race

package nesting

// hostileTableEntries is the full hostile fixture scale for standard test
// runs: 100,000-entry documents that hold the go-toml key lookup for about
// 18 seconds each. See hostile_size_race_test.go for the race-detector
// scale.
func hostileTableEntries() int {
	return 100_000
}

// repeatScale returns the sibling width, repeat count, and per-element
// key count for the repeated-header layouts. The repeat count matches the
// race build on purpose: at 100,000 one layout is a 7 GiB string, copied
// again to bytes, which is more memory than a CI runner has. 12,000 repeats
// still exceed the work limit by multiples.
func repeatScale() (distinct, repeats, elemKeys int) {
	return 4900, 12_000, 0
}
