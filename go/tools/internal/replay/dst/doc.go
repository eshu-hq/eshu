// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package dst provides a fast, hermetic, single-process deterministic
// simulation harness for queue and lease interleavings.
//
// A seeded PRNG scheduler interleaves claim, heartbeat, ack, retry/fail,
// crash, duplicate-enqueue, replay/reproject, and clock-advancement steps
// across workers competing for work items. Time comes from
// [github.com/eshu-hq/eshu/go/internal/contract/clock.Simulated], so lease expiry
// is driven by explicit Advance calls and never by sleeping.
//
// The in-memory queue/lease model mirrors the state transitions formalised
// in specs/formal/ReducerLease.tla, specs/formal/ProjectorGeneration.tla, and
// specs/formal/ProjectorDuplicateEnqueue.tla (enqueue keyed by
// (key, generation), insert-or-dedup): a claim advances the fence token and
// attempt_count by exactly one each, holder writes are fenced by (token,
// claim epoch, unexpired lease), a stale holder's write is refused, and a
// reopen (replay or reproject) flags the row owed — against claimed, pending,
// retrying, and succeeded/dead-letter rows alike — preserving attempt_count
// so a stale holder can never match a newer claim. A flagged row's ack
// returns it to pending, never succeeded (no lost reopen). The per-scope
// active generation pointer never moves backward (no orphan or superseded
// activation).
//
// After every step (and after each drain claim/ack) the harness checks: no
// double live lease per conflict key, token and attempt_count each equal to
// the ghost per-row claim count, at most one row per (key, generation),
// stale-write refusal, an owing (reopened) row is never succeeded, and —
// once faults heal and the drain phase runs — eventual drain to a terminal
// status. Any failure is reproducible from a single seed via [Run] (or the
// -dst.seed test flag, seed 0 included), which reports the seed and a compact
// transition trace. [ErrNotDrained] wraps [ErrInvariant].
//
// The test-only fault hooks on [Config] (brokenFence, tokenNotAdvanced, and
// attemptNotAdvanced, mirroring MutantReducerTokenNotAdvanced.tla) are
// unexported: only this package's tests can set them, to prove the harness
// catches those broken guards deterministically. Intentional deviations from
// the production SQL (atomic claim, one clock, live-only keyFree, no scope
// fence) are listed in the package README.
package dst
