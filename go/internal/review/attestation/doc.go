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
// receipt, or pass a receipt-less lane (Lanes), or spend an owner order
// (OwnerOrders). Every decision appends one line to push-log.jsonl.
//
// Lanes proves tier S, row 4a, a one-file conflict fix or an identical rebase
// from git objects, measured from the receipted head (the anchor) so every
// limit is cumulative since the last review. Its numbers and path lists come
// from specs/review-lanes.v1.yaml (LaneSpec), which the hook reads from the
// anchor commit and never from the worktree: lanes run after a receipt failed
// to verify, which a dirty tree can cause, so a worktree edit would otherwise
// widen the caps. A delta that touches the spec is never tier S.
//
// OwnerOrders spends one owner push-order token (OwnerOrderToken). The kit's
// prompt hook mints a kind=prompt token bound to the harness process of the
// owner's session; MintTerminalOrder mints a kind=terminal token bound to a
// branch and worktree, and refuses any caller with an agent ancestor. The ps
// lookups run /bin/ps or /usr/bin/ps by absolute path, because a ps shim on
// PATH could otherwise turn an agent push into a human one.
//
// The package runs git as an external process and reads the process table
// through ProcessTable, so tests inject ancestry. It holds no global state.
package attestation
