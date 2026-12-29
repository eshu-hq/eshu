// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package cigates is the typed core of the CI gate registry (#4213, drift #4220).
//
// It answers both which credential-free verifiers should run locally and which
// path-selected blocking CI checks must pass before a pull request can merge.
//
// # Registry
//
// The gate registry lives at specs/ci-gates.v1.yaml. Load reads and structurally
// validates it (unique IDs, non-empty triggers, valid enum values, CI-only reason
// required when local is absent). A local-only gate can carry local_only_reason
// so callers that require proof orchestration can distinguish intentional local
// proofs from stale CI metadata. The result is a *Registry whose Gates slice
// preserves the YAML order for deterministic output. Local.TestCommand remains
// declarative in this package. Gate.ShouldRunSelfTest narrows it only when the
// registry declares self_test_triggers; an absent declaration runs the distinct
// self-test whenever the primary gate is selected.
//
// # Selection
//
// (*Registry).Select(changed []string, tier Tier) evaluates each gate in
// registry order and returns a []Selection. Each Selection records whether the
// gate was chosen, skipped (trigger mismatch or tier exceeded), or CI-only. The
// function is a pure, hermetic function of its inputs: selection never reads
// the tree, so `ci-gates select --paths-from` is reproducible from its inputs
// alone. Validate is the exception and only for trigger resolution — see
// Validation below.
//
// # Required checks
//
// (*Registry).RequiredGates(changed []string) selects every matching blocking
// CI job regardless of local tier or availability. A docs-set path (nested
// markdown, scoped JSON; see IsDocsSetPath) only selects through triggers
// that can match docs-set paths alone, so a README-only change selects the
// hygiene and docs gates without pulling in code gates — keeping registry
// selection, PR-plan workflow selection, and the code filter in agreement.
// (*Registry).AllBlockingGates
// selects every blocking CI job without path filtering, for callers whose
// changed-path listing was truncated (giant PRs past the pull-files endpoint
// cap): over-selection fails closed in the safe direction. The top-level
// required status manifest names the repository's required contexts, marks the
// ones the live GitHub ruleset requires (RulesetRequired, default true), and
// names at most one trusted aggregate publisher, which the ruleset need not
// require. A manifest with no publisher enforces its ruleset-required contexts
// directly. Matrix jobs use explicit concrete check names.
//
// # Validation
//
// (*Registry).Validate(repoRoot string) checks that every local command's script
// file (and test_command, when present) and every CI workflow file exist on
// disk, and that every gate trigger still names something real. It accumulates
// all errors so a single pass surfaces every broken reference.
//
// The two trigger shapes carry different evidence. A literal trigger is
// stat-checked, with guards against one that escapes the repository root
// directly or through a symlink (#6055). A glob trigger must select at least
// one FILE git tracks at repoRoot (#6159); zero matches is an error, because a
// trigger that matches nothing can never select its gate, leaving the gate
// reading as wired for a surface it no longer guards. Both shapes reject a
// trigger naming a directory: Select is handed changed paths, and those are
// always files, so a trigger stopping at a directory can never select either.
// The spelling that works is "dir/**", which the error names. Resolving that is the one place this package runs git,
// and it is why Validate — unlike Select — is a reader of the work tree rather
// than a pure function; a tracked path set that cannot be read, or that comes
// back empty, is an error too, never a skip. That git call runs with the
// ambient repository pointers stripped, so an inherited GIT_DIR cannot make it
// verify triggers against a different checkout and still report success.
//
// # Drift (#4220)
//
// DriftCheck(repoRoot, *Registry) keeps .pre-commit-config.yaml and
// .github/workflows/ in lockstep with the registry. It fails when a local hook
// is neither a gate's HookID nor a declared HygieneHook, when a gate's HookID is
// missing from the hook config or sits at a stage inconsistent with its tier,
// when a workflow file is registered in neither a gate nor NonGateWorkflows (or
// in both, or is a stale allowlist entry), when a gate's CI.Job does not name a
// real check in its CI.Workflow — a job name, job key, or append_gate display,
// not the workflow title (#5010) — when a gate's literal (non-glob) trigger
// is not matched by its CI workflow's dorny/paths-filter block, for a gate
// whose filter key resolves either through an append_gate matrix dispatch
// (#5855) or through a job gated on a paths-filter output via
// needs.<job>.outputs.<key> (#5546) — or when a gate whose
// scripts/verify-*.sh is executed by exactly one workflow declares a
// different ci.workflow (#5748) — when scripts/lib/trivy-skip-dirs.sh, the
// shared skip-dirs derivation helper, is not provably wired to read
// specs/trivy-skip-dirs.txt, the single authoritative skip-dirs list, or
// scripts/dev/trivy-fs-local.sh and security-scan.yml's trivy-fs job are not
// each provably wired to INVOKE that helper — or when a gate's own local
// script, or a scripts/ file that script sources, is matched by none of that
// gate's triggers, which would let a PR editing only the verifier skip the
// gate locally and first fail in CI (#5762). Filter matching mirrors dorny's
// own rule:
// each pattern is compiled separately, a leading ! negates that pattern, and
// the predicate-quantifier decides whether ANY (default) or EVERY pattern must
// match. The script-correspondence check counts only executable `run:` blocks
// as running a script, since a paths filter watches a path rather than
// invoking it, and it skips rather than reports when no workflow runs the
// script (CI legitimately uses a different entrypoint than the local gate) or
// when several do (no single owner). It also validates the trusted aggregate
// publisher's workflow_run source, event boundary, serialized per-head
// concurrency, first-step pending invalidation, permissions, default-branch
// checkout, secret independence, status-publishing command, and
// cancellation-safe terminal condition. It also validates the actual
// verdict that publisher puts on the head SHA for each await exit code
// (#6075, #6189).
//
// DriftCheck also fails when a job in a workflow that a blocking gate names is
// owned by no gate and is not a transitive needs dependency of an owned job
// (jobownership.go). ci-gates await matches only declared check names, so an
// unowned job could fail without blocking a merge (#7807). Advisory rows and
// required_status_checks entries count as owners; a dependent whose if:
// disables the implicit success() (always(), cancelled(), failure(),
// !cancelled(), or success() combined with || or !) covers only the needs
// whose result it reads, and not the needs behind them. A blocking
// owner row must also list only literal triggers that the workflow's
// pull_request paths: matches (or that no paths-ignore: entry matches), so a
// selected check is one the workflow starts (ownerrowtriggers.go). There is no
// exception list.
//
// DriftCheck also pins the docs-cli-env-refs CI step in the decoded
// static-contract workflow (docsclienvrefs.go, #12118): exactly one
// jobs.gate step runs the gate script, that step carries no
// continue-on-error, no `if`, no `shell`, no `working-directory` (any value
// — key presence retargets the step's cwd), and no `env` key at all (it
// needs none), the job carries no continue-on-error key with its one `if`
// equal to the plan selector, the workflow-level defaults.run.shell (when
// present) and the REQUIRED jobs.gate defaults.run.shell both decode to
// bash so no workflow default can govern the step, no
// defaults.run.working-directory key appears on the job or at the workflow
// level (any value — key presence is the violation), and no workflow- or
// job-level `env` key names a checker knob (the ESHU_DOCS_CLI_ENV_*
// variables the gate script reads) or a shell-shaping key (BASH_ENV, ENV,
// PATH, LD_PRELOAD, LD_LIBRARY_PATH, SHELLOPTS, BASHOPTS). The assertion
// reads the parsed structure, never line spellings, because two rounds of
// spelling guards were bypassed by YAML forms that decode to the same
// neutering keys.
//
// That last part is not read out of the workflow's text -- it is observed.
// EvaluatePublisher runs the publisher step's own shell under bash with `gh`
// replaced by a recorder, once per exit code, and the contract is asserted
// against the argv the publisher actually handed it: 0 posts success, 10
// posts failure, 11 posts nothing, 12 and anything unclassified post error,
// 13 posts error, every publish carries the required context and targets the
// head SHA it was given, and no two outcomes describe themselves identically.
// Four review rounds tried to prove the same thing by matching substrings in
// that step, and three of them were defeated by an ordinary prose comment
// moving an anchor; a spelling nobody anticipated cannot hide from an
// assertion that never looks at the spelling (#6194 is the same lesson at
// nine rounds' length). The harness is hermetic -- one empty PATH entry, a
// private HOME, empty token variables, a bounded timeout -- and its
// boundaries are documented on EvaluatePublisher itself. Like the rest of the
// package it needs no network, Docker, or credentials.
//
// # Script audit
//
// AuditScripts inventories every tracked regular .sh file present in the
// working tree and reports typed evidence from registry commands and triggers,
// workflow run blocks, literal source edges, and other exact repo-relative
// mentions. Gate triggers are selection coverage and do not count as usage
// references. The unreferenced status is an investigation signal only; it does
// not mean a manual or externally invoked script is unused, redundant,
// orphaned, or safe to delete.
//
// # Glob matching
//
// MatchGlob implements a small doublestar matcher (** crosses segments, * stays
// within one segment, all other characters are literal) with no external
// dependencies.
package cigates
