// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package posture serves bounded fleet compute vulnerability posture HTTP
// endpoints backed by the cloud_vulnerability_posture_current and
// cloud_account_metadata_current Postgres read models:
//
//   - GET /api/v0/security/compute-posture (capability "security.compute_posture.list")
//   - GET /api/v0/security/compute-posture/summary (capability "security.compute_posture.summary")
//
// Both routes enforce scoped tenant isolation with empty-grant short-circuit
// (TruthBasisNoBackendRead, zero backend reads), deterministic ordering,
// bounded limits, optional ECR runtime exposure inheritance via
// go/internal/security/exposure, explicit truth.omissions disclosures, and
// OpenTelemetry metrics and spans.
package posture
