// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package engine evaluates a correlation rule pack against a candidate slice
// and produces deterministic admission outcomes.
//
// When `rulePack.Declarative` is populated (true for all shipped embedded
// `correlation-pack/v1` YAML packs), `Evaluate` executes the pack through
// `correlation/pack/evaluator` with full `extract_key`, `match`, `admit`,
// `derive`, `explain`, and `abstain_ambiguous` semantics — equal-confidence
// competing candidates abstain as `CandidateStateAmbiguous` rather than
// breaking ties by identifier. For ad-hoc inline test packs without a
// `Declarative` pack, `Evaluate` runs the legacy `admission.Evaluate` path.
// Results are returned in deterministic `(CorrelationKey, State, ID)` order.
package engine
