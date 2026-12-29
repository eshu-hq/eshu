// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package store is the single-transaction retirement store over the
// repository_retirements tombstone table: it opens tombstones, fences
// repositories (including derived go-reachability scopes), purges retired
// repositories, stamps the intent barrier, captures graph retract keys,
// and reads tombstone summaries and pages. It is a clean leaf of
// storage/postgres with no upward or parent-package imports. The parent
// package keeps compatibility aliases for existing callers and owns the
// ingestion-side derived-scope gate that stays with the ingestion store.
//
// [RetirementStore] inserts and reads open tombstones and previews a
// retirement without writing. [RetirementFencer] fences a repository in
// one transaction: it locks the scope set (derived scopes included),
// supersedes live generations, marks projector and reducer rows, nulls
// active pointers, and asserts nothing live remains under lock. An
// optional [GoEvidenceFencer] retracts active go-reachability evidence
// before the fence transaction opens. [RetirementPurger] purges fenced
// repositories behind the terminal gate, pre-counts cascade deletes in
// the deleted-row ledger, and completes or claims tombstones under the
// derive lock budget. [RetirementBarrierStore] stamps the intent barrier
// and re-asserts scope quiescence for the runner stages.
package store
