// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

// replayLedgerGrants are the admin_replay_requests rows every operation that
// claims an idempotency key on the shared ledger holds: the claim
// INSERT ... ON CONFLICT DO NOTHING, the duplicate-key read, and the
// finalize UPDATE. Replay, reopen and recover_generations claim the
// mandatory body idempotency_key; backfill, dead_letter, skip and reindex
// claim the optional Idempotency-Key header only when a request sends it,
// and run no ledger statement otherwise. The fingerprint names the
// operation, so a key one operation used answers 409 on another. The
// replayed_count, request_fingerprint and work_item_ids SELECT units are
// needed only by the duplicate-key read.
var replayLedgerGrants = []Grant{
	{
		Kind: ObjectTable, Schema: "public", Table: "admin_replay_requests", Privilege: PrivilegeInsert,
		Columns: []string{"created_at", "idempotency_key", "request_fingerprint", "status"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "admin_replay_requests", Privilege: PrivilegeSelect,
		Columns: []string{"idempotency_key", "replayed_count", "request_fingerprint", "status", "work_item_ids"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "admin_replay_requests", Privilege: PrivilegeUpdate,
		Columns: []string{"completed_at", "replayed_count", "status", "work_item_ids"},
	},
}
