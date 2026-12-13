// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package readmodel serves bounded, cursor-paged HTTP reads and service-story
// posture summaries over the migration 497 supply-chain current-state read
// models (sbom_components_current and security_scanning_alerts_current).
//
// Security invariant: secret-scanning alert rows are strictly metadata-only.
// No SQL projection, struct field, or JSON payload ever carries a raw secret
// value, matched snippet, SARIF message, or free-text dismissal comment.
package readmodel
