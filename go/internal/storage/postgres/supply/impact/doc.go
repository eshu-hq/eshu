// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package impact owns the Postgres supply-chain impact evidence-loader wiring,
// winners reader adapter, supports backfill marker constant, and the resumable
// package-manifest consumption-key sidecar backfill.
//
// [NewAuthorizedSupplyChainImpactEvidenceLoader] and
// [NewAuthorizedSupplyChainImpactEvidenceLoaderWithTelemetry] construct
// supply/evidence.AuthorizedSupplyChainImpactEvidenceLoader wired with explicit
// [FactStoreSeams] supplied by the caller (for example
// storage/postgres.AuthorizedImpactFactStoreSeams).
//
// [WinnersReader] adapts supply/winners advisory-group winner queries and
// active finding CVE discovery behind advisory.WinnersReader and
// ListActiveFindingCVEIDs.
//
// [PackageManifestConsumptionKeyBackfill] and
// [PackageManifestConsumptionKeysReady] drive and probe the paged, resumable
// sidecar backfill over package_manifest_consumption_keys and
// package_registry_identity_keys, logging per-scope rebuild progress and
// pre-SBT upgrade-hop warnings.
//
// This package is a storage leaf: it imports only Postgres leaf packages
// (backfill, consumption, db, facts/keys, internal/pgshared, queue/reducer,
// supply/evidence, supply/winners), contracts, facts, and telemetry, and never
// imports the parent storage/postgres package.
package impact
