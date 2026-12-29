// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package telemetrycov implements the X2 telemetry-coverage static-analysis gate.
//
// It verifies that docs/internal/observability/telemetry-coverage.md (plus its
// sibling telemetry-coverage-<area>.md part files, excluding
// telemetry-coverage-notes.md) agrees with go/internal/telemetry/instruments.go
// and first-party metric registrations across the repository:
//
//   - Every part file beside the index is linked from the index.
//   - Every required eshu_dp_* metric referenced in a table row is registered
//     in Go source under go/, sdk/, or examples/ (with metric-cell-only
//     retirement exemptions for marker-first No-Observability-Change: rows).
//   - Every metric registered in go/internal/telemetry/instruments.go is
//     documented in the X1 doc set.
//   - Every new pipeline-stage *.go file added since the resolved diff base is
//     covered by a doc row carrying a real signal (an eshu_dp_* metric,
//     No-Observability-Change: marker, or "(no metric" prefix).
//   - Every stage-table row in the X1 doc set is well-formed (non-blank stage,
//     path/glob, signal, and category columns) and names existing target(s).
//   - Every synchronous instrument field on inst.<Field> in instruments.go is
//     referenced in at least one tracked non-test file outside instruments.go.
//   - Histogram bucket boundary sets agree bidirectionally between the X1 doc's
//     histogram-buckets sections and instruments.go.
//   - The machine-readable metric registry (specs/telemetry-registry.v1.json)
//     agrees byte-for-byte with every registered eshu_dp_* and eshu_runtime_*
//     metric across the repository.
//
// Callers invoke Run for the telemetry-coverage gate (--repo-root, --base, or
// ESHU_TELEMETRY_COVERAGE_* / GITHUB_* environment overrides), and RunRegistry
// for `ci-gates telemetry-registry` (--repo-root, --output, --write | --check)
// to regenerate or drift-check specs/telemetry-registry.v1.json. Both return
// nil on clean verification and ErrDrift (or another non-nil error) after
// writing per-finding diagnostics and a FIX: hint to stderr.
package telemetrycov
