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
// Checker verifies the schema, the id against the file name, the expiry, the
// binding and, for a prompt token, the grammar again. A prompt token is refused
// when the pushing chain holds another harness above the bound one, because a
// nested `claude -p "push it"` mints for the child. Spending is one atomic
// rename into owner-orders/used/, so of concurrent pushes exactly one wins.
//
// A symlink anywhere on the token path (eshu-review, owner-orders, used, the
// token file) is refused, and the file is opened with O_NOFOLLOW where the
// platform has it. MintTerminal refuses a process with an agent ancestor, and the
// forced-agent override, so an agent cannot give itself an order; it never
// overwrites an existing token.
package orders
