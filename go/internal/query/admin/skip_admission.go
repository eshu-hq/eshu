// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import "context"

// SkipAdmissionContractVersion versions the #9669 D7 admission-contract
// shape for the operator skip mutation the admin skip endpoint admits
// through Store.SkipRepositoryWorkItems (POST /api/v0/admin/skip).
// Canonical mutations persist through explicit core-owned admission
// contracts: eshu-api keeps the HTTP shape and calls this versioned port,
// which the core-owned Postgres store satisfies. A breaking change to the
// mutation shape fails the frozen method-set test until that list is
// deliberately updated; bump this version alongside (manually — the bump is
// convention, the frozen list is the enforcement) so dest consumers can pin
// the shape.
const SkipAdmissionContractVersion = "v1"

// SkipAdmission is the versioned admission-contract port the API handler
// depends on instead of a direct store handle. It narrows Store to the
// single mutation the skip endpoint admits through, so the boundary is
// identity-verified by the frozen contract test rather than a parallel
// hand-maintained shape; it will back the eshu-api extraction handoff for
// this operation.
//
// D-wave consumer: D7 (admin four, per the arbiter D-wave ruling on #9669).
// The satellite records this pin in a follow-up; a satellite PR consuming
// an unminted pin is invalid. Arbiter review of the idempotency/audit
// semantics below precedes tier-C dispatch clones; termination comes last
// among mutations, only on D0-proven transport.
//
// In scope (POST /api/v0/admin/skip admits through exactly this):
//
//   - SkipRepositoryWorkItems dead-letters one repository's pending,
//     retrying, or failed work items. The core-owned Postgres store
//     satisfies it.
//   - ResolveReopenTarget resolves the selector without mutating
//     anything, so a keyed skip refuses an ambiguous selector before the
//     idempotency claim (v1, #11759). Skip and reopen share this
//     resolver; the core-owned Postgres store satisfies it.
//
// Explicitly OUT, recorded not silently assumed:
//
//   - There is no sibling read route on this path, so no read port is
//     frozen here.
//   - Store-as-a-whole stays out: pinning it would grant the replay,
//     reopen, dead-letter, and backfill mutations this operation never
//     calls — a blanket pin, which the arbiter ruling forbids.
//   - ReadStore stays out: the mutation performs no bounded-list read.
//   - RecoveryService stays out: refinalize and recover-generations are
//     different operations with their own pin.
//   - audit.Appender stays out: it is the shared cross-family audit port
//     (replay, reopen, recover-generations, identity and provider
//     mutations all append through it). Pinning it here would be a blanket
//     pin; the audit contract below names it instead of embedding it.
//   - Clock and FinalizeTimeout are handler fields, not ports, so there is
//     no method set to freeze; the bounds they imply are stated in
//     the contract below.
//
// Idempotency/audit contract (#11759, implemented on the replay pattern the
// arbiter ruling on that issue binds): the key is optional. Without an
// Idempotency-Key header the request runs as before and claims nothing: a
// re-run touches only rows still pending, retrying, or failed, and
// concurrent duplicates both execute. With the header the endpoint claims
// the key on the shared admin_replay_requests ledger in one autocommit
// statement before the update, so a same-key retry answers the recorded
// count and work item ids, a concurrent same-key request answers 409 in
// progress until the first one records its outcome, and a key reused for a
// different request answers 409. The ledger is pinned as
// acknowledgement.ReplayLedgerAdmission, named here and not embedded: the
// parent package must not import its child. A keyed skip first resolves the
// selector through ResolveReopenTarget, so an ambiguous selector answers 409
// (skip_refused_ambiguous_scope) with the key unconsumed. After the mutation
// commits, the ledger finalize (keyed only) and the accepted audit event
// (skip_accepted) run on Handler.finalizeContext, detached from the request
// cancel and bounded by Handler.FinalizeTimeout (default 2s via
// defaultFinalizeTimeout), the append bounded by audit.AppendTimeout. Deny
// events (an invalid or reused key) append via audit.Appender before any
// mutation. A failed mutation or finalize leaves the key in_progress (409 on
// retry until the 1h claim-time CAS expiry DefaultInProgressExpiry lets a
// same-fingerprint retry atomically reclaim it, #11765), and a failed finalize
// writes no accepted event.
//
// Rollback: revert this pin. The seam is unwired — no handler, route,
// or caller depends on it yet — so rollback moves no traffic and
// changes no data.
type SkipAdmission interface {
	SkipRepositoryWorkItems(ctx context.Context, repoID string, note string) ([]WorkItem, error)
	ResolveReopenTarget(ctx context.Context, scopeID string) (scope string, generation string, err error)
}

var _ SkipAdmission = Store(nil)
