// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

// replayLedgerGrants are the admin_replay_requests rows held by the seven
// reclaimable operations that claim an idempotency key on the shared ledger:
// the claim INSERT ... ON CONFLICT DO NOTHING RETURNING created_at, the
// duplicate-key read, the claim-time CAS reclaim UPDATE of stale in_progress
// rows (#11765), and the created_at-fenced finalize UPDATE. Replay, reopen,
// acknowledge and recover_generations claim the mandatory body idempotency_key;
// dead_letter, skip and reindex claim the optional Idempotency-Key header only
// when a request sends it, and run no ledger statement otherwise. The
// fingerprint names the operation, so a key one operation used answers 409 on
// another. The replayed_count, request_fingerprint and work_item_ids SELECT
// units are needed only by the duplicate-key read; the created_at and
// reason_code UPDATE units are needed only by the CAS reclaim UPDATE.
var replayLedgerGrants = []Grant{
	{
		Kind: ObjectTable, Schema: "public", Table: "admin_replay_requests", Privilege: PrivilegeInsert,
		Columns: []string{"created_at", "idempotency_key", "request_fingerprint", "status"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "admin_replay_requests", Privilege: PrivilegeSelect,
		Columns: []string{"created_at", "idempotency_key", "replayed_count", "request_fingerprint", "status", "work_item_ids"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "admin_replay_requests", Privilege: PrivilegeUpdate,
		Columns: []string{"completed_at", "created_at", "reason_code", "replayed_count", "status", "work_item_ids"},
	},
}

// replayLedgerNoReclaimGrants are the admin_replay_requests rows held by
// backfill, whose keyed path (RequestBackfillKeyed) claims and inserts in one
// transaction and never reclaims stale in_progress rows (#11765). It keeps
// SELECT(created_at) for INSERT ... RETURNING created_at, the duplicate-key
// read, and the CompleteReplayIdempotency WHERE created_at = $7 fence, while
// omitting created_at and reason_code from UPDATE.
var replayLedgerNoReclaimGrants = []Grant{
	{
		Kind: ObjectTable, Schema: "public", Table: "admin_replay_requests", Privilege: PrivilegeInsert,
		Columns: []string{"created_at", "idempotency_key", "request_fingerprint", "status"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "admin_replay_requests", Privilege: PrivilegeSelect,
		Columns: []string{"created_at", "idempotency_key", "replayed_count", "request_fingerprint", "status", "work_item_ids"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "admin_replay_requests", Privilege: PrivilegeUpdate,
		Columns: []string{"completed_at", "replayed_count", "status", "work_item_ids"},
	},
}
