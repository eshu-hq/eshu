// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package preenqueue implements the read-only, fail-closed pre-enqueue-check
// gate (invoked via `ci-gates pre-enqueue-check`).
//
// It verifies eight independent arms before a pull request is approved for
// merge:
//
//   - pr-state: PR is OPEN, not draft, and headRefOid matches the expected SHA.
//   - merge-main: git merge-tree --write-tree against <remote>/main is clean,
//     reporting base drift (commits ahead and files modified on both sides).
//   - merge-queue: clean merge-tree against the main merge-queue tip (or
//     "queue empty" when no other PR is queued).
//   - checks: ruleset-required contexts (loaded from specs/ci-gates.v1.yaml)
//     are success, no latest-attempt check run or commit status is red, no
//     reviewd / reviewd/* status is pending/expected, no superseded red attempt
//     lacks a valid --dispositioned waiver (restricted to non-ruleset,
//     non-reviewd checks whose latest attempt is green), and mergeStateStatus
//     is CLEAN (or UNKNOWN/CLEAN when already IN-GROUP).
//   - threads: zero unresolved review threads and latest non-dismissed reviewd
//     review on HEAD from ESHU_REVIEWD_AUTHORS is not blocking.
//   - body: at least one issue reference, no AI attribution (shared pattern in
//     scripts/lib/common/ai-attribution-pattern.sh), and no environment/organization
//     identifier (shared pattern in scripts/lib/common/private-identifier-pattern.sh).
//   - shape: the installed publish skill's check-shape.sh --pr prints no FAIL
//     line (a missing install exits 2, never skips).
//   - closing: no undeclared closing keyword in the PR title, PR body, or
//     branch commits outside the first body line's declaration.
//
// Exit codes: 0 when all eight arms pass, 1 when any arm fails, and 2 on usage
// or environment setup errors (recoverable via ExitCode).
package preenqueue
