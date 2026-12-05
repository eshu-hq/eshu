// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package attestation binds the exact inputs of a semantic review to a branch
// and decides, at push time, whether a push needs that binding.
//
// A Receipt records the base, head, diffs, commit range, clean worktree,
// submodules, PR claims, review packet and verdict. Capture writes one and
// Verify recomputes it. Each worktree keeps its review files under its own git
// dir, in eshu-review/<branch>/ (see DefaultPaths), so they never dirty the tree.
//
// PrePush is the decision behind the pre-push hook. It first classifies the
// push: an agent push has a known agent harness executable in its process
// ancestry (Classify, Ancestry); environment markers are logged evidence only.
// A human push passes with a logged line. An agent push must carry a matching
// receipt, or pass a receipt-less lane (LaneChecker) or an owner order
// (OwnerOrderChecker). Every decision appends one line to push-log.jsonl.
//
// The package runs git as an external process and reads the process table
// through ProcessTable, so tests inject ancestry. It holds no global state.
package attestation
