// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package readmodel serves bounded, cursor-paged HTTP reads and service-story
// posture summaries over the migration 497 supply-chain current-state read
// models (sbom_components_current and security_scanning_alerts_current).
//
// Scanning alert reads also consult security_scanning_alert_coverage_current
// (migration 534, #12785): when a scope in the caller's grant has an
// incomplete latest-generation verdict, the list handlers disclose a
// bounded_coverage truth omission and the posture summaries set
// coverage_incomplete, so a page-capped generation never reads as the full
// alert set.
//
// Security invariant: secret-scanning alert rows are strictly metadata-only.
// No SQL projection, struct field, or JSON payload ever carries a raw secret
// value, matched snippet, SARIF message, or free-text dismissal comment.
package readmodel
