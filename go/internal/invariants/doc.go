// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package invariants holds the repository-wide tests for rules that used to
// live only in the scoped AGENTS.md files removed for issue #12036.
//
// The package has no production code. Its tests parse every Go file under
// go/ and sdk/, whatever its build tags, and check import bans recorded in
// specs/agents-invariant-audit/ledger.tsv together with a few structural
// rules over fixed package sets.
package invariants
