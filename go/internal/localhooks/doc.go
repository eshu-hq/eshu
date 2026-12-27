// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package localhooks manages idempotent git post-commit and post-checkout
// auto-refresh hook blocks and MCP client configuration snippets (`claude`,
// `codex`, `antigravity`) for zero-Docker local SQLite code-graph workflows.
//
// Hook installation resolves the repository's git hooks directory via
// `git rev-parse --git-path hooks` and fails closed with ErrExternalHooksDir
// when the target resolves outside the repository's git common directory
// unless HookOptions.AllowExternalHooksDir is true.
//
// This package uses Go standard library packages only and remains CGO_ENABLED=0
// pure Go.
package localhooks
