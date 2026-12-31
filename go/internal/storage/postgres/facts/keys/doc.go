// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package factkeys owns writes, convergence probes, and explicit deletes for
// the four per-fact key sidecar tables (`relationship_reference_candidate_keys`,
// `package_manifest_consumption_keys`, `package_registry_identity_keys`, and
// `security_alert_reconciliation_keys`).
//
// Key writers (`RefreshRelationshipReferenceCandidateKeys`,
// `RefreshPackageManifestConsumptionKeys`, `WritePackageManifestConsumptionKeys`,
// `RefreshPackageRegistryIdentityKeys`, and
// `RefreshSecurityAlertReconciliationKeys`) populate the sidecar rows for
// accepted streamed facts inside the ingestion commit transaction.
//
// Explicit deletes avoid per-fact foreign-key cascade triggers (#7420) during
// retention prunes: generation retention calls `DeleteGenerations` before
// deleting `scope_generations`, and `DeletePage` before an over-limit chunk
// page's fact delete, in the caller's transaction. Both run tables in `Deletes`
// order keyed on `(scope_id, generation_id, fact_id)`. `OrphanCensusSQL` and
// `OrphanCleanupSQL` inspect and clean any orphan rows, and
// `CheckRetiredKeyBackfillConvergence` probes convergence of retired key
// backfill triggers.
package factkeys
