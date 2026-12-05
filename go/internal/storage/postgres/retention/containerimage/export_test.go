// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package containerimageretention

// Stage names exposed to external package tests for deterministic concurrency
// interleaving proofs.
const (
	StageClassifyForTest       = stageClassify
	StageDeleteSupportsForTest = stageDeleteSupports
)

// SetAfterStatementForTest installs a per-stage synchronization hook on opts
// for deterministic concurrency tests.
func SetAfterStatementForTest(opts *Options, hook func(stage string) error) {
	opts.afterStatement = hook
}
