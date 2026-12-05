// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package lanes proves, from git objects alone, that an agent push needs no
// fresh review receipt. Checker implements attestation.LaneChecker for four
// lanes: tier S, row 4a, a one-file conflict fix and an identical rebase.
//
// Every lane measures from the anchor: the receipt of the last reviewed head. The
// anchor's repository, worktree and branch must match this push and its claims,
// packet and verdict hashes must still match, so an edited review record is
// refused. Limits are cumulative since the anchor, so ten small pushes cannot
// stack up; a new capture moves the anchor.
//
// All numbers and path lists come from specs/review-lanes.v1.yaml (Spec). The
// hook reads it with `git show <anchor head>:<SpecPath>`, never from the
// worktree: lanes run after a receipt failed to verify, which a dirty tree can
// cause, so a worktree edit would otherwise widen its own caps. The spec path is
// also fixed in Go as an excluded path, so a delta that touches the spec is
// never a receipt-less lane. An anchor that lacks the spec has no lanes.
//
// Excluded paths (gate, hook and agent-rule files, everything under .github/, the
// hook's own Go source, and any path a gate definition names) never pass a lane.
// A test-class file that already exists may only gain lines after its last line:
// a deleted, changed or inserted line fails tier S, because wrapping existing
// assertions (a here-document, an `if false` block, a comment) adds lines without
// removing one. No added line may match a skip pattern either. A binary file, a
// symlink and a submodule fail tier S.
//
// A rebase is replayed commit by commit with `git merge-tree --write-tree`. A
// clean replay must equal the rebased tree. A conflicted replay may differ only
// inside the conflict regions, and each region is measured: the choice count is
// the number of resolution lines that are on neither side plus the number of
// main's lines the resolution drops. A file whose markers cannot be measured (a
// second "=======" in a region, a marker-like line in plain text, a NUL byte) is
// refused. The replay base is the local refs/remotes/origin/main.
//
// Checker holds no state and writes nothing. It fails closed: any git error, a
// bad spec or an unreadable anchor yields a refusal with a reason, never a pass.
package lanes
