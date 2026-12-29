// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package script owns the versioned, fail-closed Layer 4 fault-injection
// script schema (Script, FaultOp, Trigger, Target, fault-kind and lane
// constants, and Parse/Load/Validate).
//
// This package has zero internal imports so both the in-binary Cypher fault
// decorator (go/internal/storage/cypher/fault/executor, behind the
// ifafaultinjection build tag) and the hermetic fault replay harness
// (go/internal/replay/faultreplay) share one schema without pulling replay or
// reducer packages into storage or runtime wiring.
//
// Every Trigger field accepted by Validate is an ordinal over observed events
// (claim count, intent position, statement position, phase-group count) or a
// stable string identifier (intent ID, Cypher substring). Non-ordinal trigger
// fields (duration, wall-clock timestamp, random seed), unknown JSON keys,
// trailing JSON content, and cross-kind trigger fields are rejected
// fail-closed.
package script
