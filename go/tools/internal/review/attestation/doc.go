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
// receipt, or pass a receipt-less lane (LaneChecker), or spend an owner order
// (OwnerOrderChecker). Every decision appends one line to push-log.jsonl.
//
// The two checkers are seams. This package defines their request and verdict
// types and refusing defaults (NoLanes, NoOwnerOrders); the real checkers live
// in the subpackages attestation/lanes and attestation/orders, which import this
// package, and go/tools/internal/devcmd/ci-gates wires them into PrePushDeps. That direction keeps
// the import graph acyclic.
//
// When an agent push names several refs, every ref's rules are checked before
// any owner order is spent, because an order covers one whole push.
//
// GitRepo runs git as an external process with the ambient repository pointers
// (GIT_DIR and friends) removed; the subpackages use it too. The process table is
// read through ProcessTable, and the ps lookups run /bin/ps or /usr/bin/ps by
// absolute path with LC_ALL=C and TZ=UTC, because a ps shim on PATH could
// otherwise turn an agent push into a human one and a different time zone would
// print a different start time for the same process. The package holds no global
// state.
package attestation
