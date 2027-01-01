// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package pack defines the correlation-pack/v1 document: the typed shape of a
// declarative correlation rule pack, its strict decoder, its canonical SHA-256
// digest, and its validator.
//
// A pack declares inputs (fact kinds and scope mode), indexes (with an explicit
// conflict policy), five kinds of rules (extract_key, match, admit, derive,
// explain), a tie policy, a truth ceiling, hard limits, output templates, and a
// retraction key. Decode is the only entry point that accepts bytes: it
// rejects unknown fields, duplicate or case-mismatched JSON keys, trailing data,
// and a second YAML document, applies the documented defaults, and runs Validate.
//
// Validate enforces the whole contract before any evaluation: a closed set of
// normalizers and predicate operators, finite confidences, anchored RE2
// regexes, unique rule, index, input, and output names, resolvable references,
// and every hard cap re-exported from github.com/eshu-hq/eshu-sdk/rulepack. A
// pack's own Limits may lower a hard cap but never raise it, and every limit
// is required, so no pack runs unbounded. A pack cannot declare a truth
// ceiling above CoreTruthCeiling.
//
// Digest hashes the compact JSON encoding of the normalized typed value, so one
// pack hashes identically as YAML or JSON, in any key order, with defaults
// spelled out or omitted. The committed JSON Schema at
// specs/schemas/correlation-pack.v1.schema.json documents the same shape; a
// test keeps the two in lockstep. Evaluation lives in the evaluator
// sub-package. This package re-exports github.com/eshu-hq/eshu-sdk/rulepack.
package pack
