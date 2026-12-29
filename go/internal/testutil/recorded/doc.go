// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package recorded loads canonical JSON parser fixtures recorded by the
// eshu-collector-git satellite binary (`record -file` and `record -tree`) and
// enforces SHA-256 source drift checks so core tests remain pure-Go
// (CGO_ENABLED=0) while staying pinned to authentic parser output.
//
// Tree fixture equivalence covers both each fact Payload and the full fact
// envelope emitted by eshu-collector-git v0.3.3 (`collector_kind`,
// `fact_kind`, `stable_fact_key`, `source_uri`, `source_confidence`); it does
// not claim raw byte equality with live satellite output. `source_confidence`
// is optional at load time (`omitempty`) until #13540 re-records the
// remaining 32 legacy tree fixtures (including the 3 under `go/tools`,
// blocked on #13507), and is tamper-bound via `payload_sha256` whenever
// present.
package recorded
