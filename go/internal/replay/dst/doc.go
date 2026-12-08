// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package dst provides a fast, hermetic, single-process deterministic
// simulation harness for queue and lease interleavings.
//
// A seeded PRNG scheduler interleaves claim, heartbeat, ack, retry/fail,
// crash, duplicate-enqueue, replay/reproject, and clock-advancement steps
// across workers competing for work items. Time comes from
// [github.com/eshu-hq/eshu/go/internal/clock.Simulated], so lease expiry
// is driven by explicit Advance calls and never by sleeping.
//
// The in-memory queue/lease model mirrors the state transitions formalised
// in specs/formal/ReducerLease.tla and specs/formal/ProjectorGeneration.tla:
// a claim strictly increases the fence token and attempt_count, holder writes
// are fenced by (token, claim epoch, unexpired lease), a stale holder's write
// is refused, and a reopen (replay or reproject) preserves attempt_count so a
// stale holder can never match a newer claim. The per-scope active generation
// pointer never moves backward (no orphan or superseded activation).
//
// After every step the harness checks: no double live lease per conflict key,
// monotonic fencing token / attempt_count, stale-write refusal, an owing
// (reopened) row is never succeeded, and — once faults heal and the drain
// phase runs — eventual drain to a terminal status. Any failure is
// reproducible from a single seed via [Run] (or the -dst.seed test flag),
// which reports the seed and a compact transition trace.
//
// [Config.BrokenFence] is a test-only fault hook that disables the fence
// token check so a regression test can prove the harness catches a broken
// guard deterministically. It defaults to false and must never be set outside
// tests of this package.
package dst
