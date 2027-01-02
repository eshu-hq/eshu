// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package engine evaluates a validated `correlation-pack/v1` pack (`pack.Pack`)
// against a candidate slice through `correlation/pack/evaluator` and produces
// deterministic admission outcomes.
//
// `Evaluate` executes the pack with full `extract_key`, `match`, `admit`,
// `derive`, `explain`, and `abstain_ambiguous` semantics — equal-confidence
// competing candidates abstain as `CandidateStateAmbiguous` rather than
// breaking ties by identifier, while a strictly higher candidate confidence
// wins and supersedes lower-confidence peers. Results are returned in
// deterministic `(CorrelationKey, State, ID)` order.
package engine
