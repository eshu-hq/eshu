// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package invariants holds the repository-wide tests for rules that used to
// live only in the scoped AGENTS.md files removed for issue #12036.
//
// The package has no production code. Its tests parse every Go file under
// go/ and sdk/, whatever its build tags, and check import bans recorded in
// specs/agents-invariant-audit/ledger.tsv, structural rules over fixed package
// sets, go/.golangci.yml exclusion and //nolint ratchets, and repository-wide
// Go hygiene rules (pipeline sleep bans, t.Cleanup context safety, compat_*
// and stdlib-shadowing shrink-only allowlists, orphaned //go:build tags, and
// telemetry metric docs parity).
package invariants
