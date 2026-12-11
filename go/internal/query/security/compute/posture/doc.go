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
// bounded limits, ECR runtime exposure inheritance via
// [GraphECRRuntimeReferenceReader] (batched, scope-filtered Neo4j reads over
// active ECS, Lambda, and Kubernetes digest references feeding
// go/internal/security/exposure; active references without a materialized
// exposure_tier fail closed as Ambiguous and scoped callers observe only
// granted scopes), explicit truth.omissions disclosures, and OpenTelemetry
// metrics and spans. A nil ECRReferences reader keeps the degraded
// ecr_runtime_exposure/enrichment_unconfigured omission.
package posture
