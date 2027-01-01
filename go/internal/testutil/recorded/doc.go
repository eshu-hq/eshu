// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package recorded loads canonical JSON parser fixtures recorded by the
// eshu-collector-git satellite binary (`record -file` and `record -tree`) and
// enforces SHA-256 source drift checks so core tests remain pure-Go
// (CGO_ENABLED=0) while staying pinned to authentic parser output.
//
// Fixture decoding is strict: FileFixture and TreeFixture loads (as well as
// live satellite equivalence checks) use json.Decoder with DisallowUnknownFields
// and reject trailing JSON data after the top-level document so unmodeled wire
// fields cannot be silently dropped outside payload_sha256. Arbitrary keys
// inside untyped Payload maps remain permitted.
//
// Tree fixture equivalence covers both each fact Payload and the full fact
// envelope emitted by eshu-collector-git v0.3.3 (`collector_kind`,
// `fact_kind`, `stable_fact_key`, `source_uri`, `source_confidence`); it does
// not claim raw byte equality with live satellite output. Every recorded
// TreeFact must carry a non-empty `source_confidence`, enforced fail-closed
// at load time and tamper-bound via `payload_sha256`.
package recorded
