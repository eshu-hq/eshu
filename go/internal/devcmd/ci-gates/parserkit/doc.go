// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package parserkit implements the `ci-gates parser-relationship-kit` gate.
//
// It enforces that parser, language-query, dead-code maturity, and
// relationship-extractor changes keep contribution docs, language/query
// support claims, maturity matrices, parser-backing and language-feature
// ledgers, documented Rust test commands, tests, and relationship proof paths
// in lockstep. Parse-only behavior is not supported query behavior.
//
// # Entrypoint
//
// Callers invoke [Run] with CLI arguments and output streams:
//
//	ci-gates parser-relationship-kit [--repo-root <path>] [--base <ref>]
//
// When `--repo-root` is omitted, [Run] honors
// `ESHU_PARSER_RELATIONSHIP_KIT_REPO_ROOT`, then `git rev-parse
// --show-toplevel`, and finally the current working directory.
//
// When `--base` is omitted, [Run] resolves the diff base in preference order:
// `ESHU_PARSER_RELATIONSHIP_KIT_BASE`, the pull-request merge ref's first
// parent (`GITHUB_EVENT_NAME=pull_request` on a two-parent HEAD),
// `origin/$GITHUB_BASE_REF` (fetched with a destination refspec without
// shallowing full clones), the merge base with `origin/main` when distinct
// from HEAD, and `HEAD~1` as a last resort. When no base commit exists, diff
// checks are skipped with a notice on stdout.
//
// # Checks enforced
//
//   - Required contribution, query-DSL, and relationship-mapping doc sections.
//   - Documented `go test` commands across `docs/**/*.md`,
//     `go/internal/parser/**/*.md`, and root `*.md`: rejects commands that
//     select relocated external `rust_test` tests (or the legacy Cargo
//     selector) from `./internal/parser` without also targeting
//     `./internal/parser/rust`.
//   - `specs/parser-backing-ledger.v1.yaml` and `support-maturity.md` rows for
//     `cloudformation`, `dockerfile`, `hcl`, and `yaml`, including existence of
//     all referenced `source_files`, `test_files`, and `docs`.
//   - `specs/language-feature-parity-ledger.v1.yaml` block validity and
//     per-language capability table claim cross-checks.
//   - `docs/public/languages/support-maturity.md` unsupported-framework row
//     invariants and per-language full/compact capability table proof checks.
//   - Diff-scoped contracts for parser, language-query, dead-code maturity, and
//     relationship sources, with a fail-closed Go token-stream exemption for
//     plain `//` comment-only edits and verified internal package moves.
//
// # Failure modes
//
// [Run] accumulates all violations across every check, prints diagnostic lines
// and the lockstep reminder to stderr, and returns a non-nil error if any
// check failed. Every heuristic (base resolution, token-stream diffing,
// internal package move verification, shell command parsing, and regexp
// evaluation) fails closed on errors.
package parserkit
