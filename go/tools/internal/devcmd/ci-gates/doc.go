// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Command ci-gates is the CLI for the CI gate registry (#4213).
//
// It provides subcommands that give local workflows and the trusted CI
// publisher one source of truth for path-selected verification:
//
//	ci-gates select   — print or explain which gates match the changed paths
//	ci-gates run      — execute the selected gates and report PASS/FAIL/SKIP
//	ci-gates await    — wait for exact blocking checks on a PR head or merge-queue commit
//	ci-gates queue-select — select workflow jobs for a merge-queue commit
//	ci-gates contexts — print the required-status context manifest
//	ci-gates audit-scripts — inventory tracked shell scripts and reference evidence
//	ci-gates validate — verify that every registry entry's script and workflow
//	exist, and that every gate declares a testing layer and a one-line purpose
//	ci-gates uncovered — print changed paths without local category coverage
//	ci-gates layers   — print the "Gates by layer" section of the gates reference
//	ci-gates review-attest — bind and verify the exact inputs of a semantic review
//	ci-gates reuse    — probe whether a previous PR head already proved this tree green
//	ci-gates parser-relationship-kit — verify parser, relationship, maturity, and docs lockstep
//	ci-gates telemetry-coverage — verify X1 telemetry coverage docs, instruments, and metric registry parity
//	ci-gates telemetry-registry — generate or drift-check specs/telemetry-registry.v1.json
//
// The backing registry is specs/ci-gates.v1.yaml, loaded and validated by the
// internal/cigates package. Await, queue-select, and reuse use GitHub APIs; the other
// subcommands are credential-free and work offline once the repo is cloned.
// No subcommand requires Docker directly.
//
// Audit-scripts is advisory. It reports typed registry, workflow, shell-source,
// and literal-mention evidence for every tracked regular .sh file present in
// the work tree. Gate triggers are reported as selection coverage, not usage. An
// unreferenced row means only that supported in-repository usage evidence did
// not name the script; it is not a claim that a manual or external caller does
// not use it.
//
// # await and contexts
//
// Await verifies an exact PR head, selects every matching blocking gate without
// applying the local tier ceiling, resolves concrete workflow/check identities
// from a trusted default-branch checkout, and fails closed until every selected
// check passes. Its exit code tells the required-gates publisher which kind of
// non-success it saw: 10 a gate concluded failure (the only code that may
// publish `failure`), 11 gates still running, 12 aggregation broke, and 13
// every selected gate terminal with at least one that never produced a verdict
// (#6189) -- CANCELLED, STALE, SKIPPED because the workflow run that owned the
// job was cancelled, or MISSING because that run was cancelled before the job
// was created at all. That is infrastructure state, not a gate result, so
// it publishes `error`. 14 is the #8617 tree-identical reuse outcome: the
// verdict was transferred from a previous head, so it publishes `success`
// with a description that names the transfer instead of claiming a fresh
// run. 15 is the #8617 smoke-tier outcome: the fast subset passed on a
// clean rebase while heavy verdicts transferred from the fully green
// replaced head, so it publishes `success` with a description that names
// the smoke shape instead of claiming every gate ran. A gate GitHub skipped
// for its own reasons is NOT in
// that set and still publishes `failure`; separating the two is the one thing
// await needs the `actions: read` scope for, and a failed lookup keeps the
// skip a failure. With --event merge_group, Await instead aggregates a
// merge-queue commit: changed paths from a three-dot compare against the
// group's fixed base SHA (parsed from --merge-group-branch, validated against
// --base-ref), and check rows from that commit's merge_group runs only.
// Contexts exposes the repository-owned required-status manifest,
// including pinned GitHub App integration IDs for live ruleset verification;
// --ruleset-only narrows it to the contexts the live ruleset requires. The
// reuse, smoke and pr-plan transfer paths keep the full list (#9094): they
// judge a previous head, whose aggregate status carries the transferred proof.
//
// # select
//
//	ci-gates select --registry specs/ci-gates.v1.yaml \
//	                --tier pre-pr \
//	                [--base origin/main] \
//	                [--paths-from paths.txt] \
//	                [--explain] [--json]
//
// Without --paths-from the changed paths are derived from git (committed vs
// --base, staged, and unstaged), mirroring scripts/dev/pre-pr.sh. Pass
// --paths-from=- to inject paths from stdin for hermetic tests.
//
// Default output: one selected gate id per line (registry order). --explain
// adds a human-readable reason for each gate. --json emits a structured
// object with selected, skipped, and ci_only arrays. --category <list> filters
// to a comma-separated set of categories (e.g. exactness,telemetry); gates
// outside the set are reported as skipped rather than dropped.
//
// # run
//
// Runs each selected gate's local.command and non-empty local.test_command via
// /bin/sh -c, deduplicates byte-identical pairs, and reuses identical commands
// across selected rows only when they share one ci.workflow/ci.job owner. The
// shared result is still attributed to every gate and applies each gate's own
// blocking disposition. The command accumulates all results and exits non-zero
// if any blocking gate failed. Advisory failures are printed but do not affect
// the exit code. --self-tests=changed skips a verifier's distinct self-test only
// when none of its declared self_test_triggers changed. --blocking-only excludes
// advisory gates, and --report-file writes command timing and reuse evidence.
// `make pre-pr` also passes --pre-pr-whole-module on its full lane. That mode
// runs registry-owned go-fmt then go-lint while go-build and go-vet run beside
// them, then reuses the exact results when normal selected dispatch reaches the
// same registry rows. The documentation-only fast lane omits the mode.

// # review-attest
//
// Review-attest capture writes a local mode-0600 receipt for the exact base,
// head, diff, commit range, clean worktree, submodules, PR claims, review packet,
// and semantic verdict. Verify recomputes those inputs after preflight. A match
// proves the reviewed inputs did not change. A mismatch voids the receipt, and
// the eshu-code-review skill names the review that follows. Omitted flags use
// the per-worktree directory <git-dir>/eshu-review/<branch>/. Review-attest
// pre-push is the pre-push hook entry: it passes a human push, and refuses an
// agent push that has no matching receipt, no proven receipt-less lane (tier S,
// row 4a, conflict fix, identical rebase; data in specs/review-lanes.v1.yaml)
// and no owner-order token. Review-attest owner-order --branch B --note "..."
// mints a terminal owner-order token and refuses when the caller has an agent
// ancestor. The logic lives in internal/review/attestation; this command only
// parses flags.
//
// When a gate command shells out to "bash scripts/verify-*.sh", run resolves
// a bash >= 4.4 (checking PATH, then /opt/homebrew/bin/bash, then
// /usr/local/bin/bash) and prepends its directory to the subprocess's PATH
// so the inner "bash" token does not silently resolve to macOS's bash 3.2,
// which lacks bash 4.0+ features such as `declare -A` (#5050). If no
// candidate qualifies, PATH is left unchanged.
//
// run also strips GOROOT from every gate subprocess's environment. The
// wrapper launches this binary via `go run` from go/, and when go/go.mod
// requests a newer Go than the host, the GOTOOLCHAIN=auto switch exports the
// downloaded toolchain's GOROOT to this process; passing it on would make any
// gate that runs `go` in a module the host toolchain satisfies (the SDK
// modules, the scorecard example) pair the host go driver with the switched
// toolchain's tools and fail with a compile/tool version mismatch. With
// GOROOT cleared, each gate's go command resolves its own toolchain from its
// own go.mod (#6113 fixed the same leak per `go install` in
// scripts/dev/precommit-go.sh).
//
// # validate
//
// Loads the registry and calls (*cigates.Registry).Validate against the repo
// root, checking that every script and workflow file referenced in the registry
// exists on disk. Exits non-zero on any integrity error.
//
// With --drift it additionally runs (*cigates.Registry).DriftCheck (#4220),
// which fails if .pre-commit-config.yaml or .github/workflows/ have drifted from
// the registry — an unregistered local hook, a gate hook_id missing or at the
// wrong stage, or a workflow that is in neither a gate nor non_gate_workflows,
// or a job in a blocking gate's workflow that no gate owns and no owned job
// needs, which await would never wait for.
//
// # uncovered
//
//	ci-gates uncovered --registry specs/ci-gates.v1.yaml --category race \
//	                   --tier pre-pr [--base origin/main] [--paths-from <file|->]
//
// Prints the changed paths that no locally-runnable gate in the requested
// categories (at tier <= ceiling) covers via a trigger. `make pre-pr`'s scoped
// race lane (#4215) uses --category race to find the changed packages no race
// gate already runs, so it races exactly those without double-racing
// registry-owned packages. A CI-only gate (no local command) does not count as
// covering.
//
// # reuse
//
// Probes whether a previous head of the same pull request already proved the
// current head's exact git tree green on every required status context
// (#8617). Candidates are the head a force-push replaced and the first
// parent; tree equality, a success verdict from every reporting source
// (latest check run and latest commit status per context), and full-run or
// versioned full-backed reuse provenance are required. Anything else fails
// closed. It prints reuse/source_sha/tree/reason lines
// for workflow outputs and is bounded to two minutes: probe failure means
// "run the gates", never a verdict.
//
// A transfer verdict needs a consumer that understands it. The
// required-gates publisher runs from the trusted default-branch checkout
// -- workflow_run always executes that version, which builds the await
// binary from the same checkout -- never from the pull request, so a pull
// request that introduces a new transfer outcome cannot rely on one to go
// green. When the skipped lanes are path-selected for the head, the
// default-branch consumer reads those skips as failures and
// required-gates-complete stays red by design, not by defect (fail-closed:
// a workflow-chosen skip of a selected gate publishes failure). The safety
// conclusion holds for a different reason: the landing head always runs
// every gate in full -- any tree change past the last proven-green head
// refuses the probe -- and a transfer is safe because its source ran every
// gate in full on the identical tree.
package main
