// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package orders spends and mints owner push-order tokens. A token lets one
// agent push through the pre-push hook without a receipt when the owner ordered
// it. Checker implements attestation.OwnerOrderChecker; MintTerminal mints the
// kind=terminal token.
//
// The token contract is shared with the eshu-agent-kit (schema
// eshu.owner-order.v1). A token lives at
// <git-common-dir>/eshu-review/owner-orders/<id>.json, valid for TTL (60
// minutes). Two kinds exist. A kind=prompt token is minted by the kit's prompt
// hook from an owner line that begins `push it` (Line, the ASCII-only grammar)
// and is bound to the harness process of the owner's session, by pid and start
// time. A kind=terminal token is minted by MintTerminal in the owner's own
// terminal and is bound to a branch and a worktree.
//
// Checker verifies the schema, the id against the file name, the time window
// (minted_at within clock skew, expires_at not before minted_at and within TTL,
// and not expired), the binding and, for a prompt token, the grammar again. A
// prompt token is refused when the pushing chain holds another harness above
// the bound one, because a nested `claude -p "push it"` mints for the child.
// Spending is one atomic rename into owner-orders/used/, so of concurrent
// pushes exactly one wins.
//
// A symlink anywhere on the token path (eshu-review, owner-orders, used, the
// token file) is refused, and the file is opened with O_NOFOLLOW where the
// platform has it. MintTerminal refuses a process with an agent ancestor on the
// CLI path, and under the forced-agent override; it never overwrites an
// existing token.
//
// Same-UID local trust boundary (NOT_COVERED): because token files are plain
// JSON under <git-common-dir>/eshu-review/owner-orders/ (writable by the same
// local UID as the agent), a process with git-dir write access can create a
// token file directly without calling MintTerminal or the kit prompt hook — the
// same local trust boundary as a self-captured receipt or `git update-ref`.
// Every lane=owner-order pass is logged to push-log.jsonl with token_id,
// token_kind, and reason alongside class=human pushes for owner audit, and CI
// remains the non-bypassable gate.
package orders
