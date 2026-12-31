// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package correlation aggregates the correlation evaluation entry points and
// operator-facing summary helpers used by the reducer.
//
// Sub-packages own the pipeline split: model holds shared types, rules holds
// the first-party rule packs, engine applies a rule pack to candidates, and
// admission evaluates confidence and structural gates. The pack sub-package
// defines the correlation-pack/v1 document, and pack/evaluator runs it with
// eight-state, abstain-by-default admission. This root package depends on
// engine and model only to derive deterministic summary counters and
// observability attributes; it does not perform admission or rule evaluation
// itself.
package correlation
