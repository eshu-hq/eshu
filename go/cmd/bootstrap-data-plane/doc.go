// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package main runs the eshu-bootstrap-data-plane binary, which applies the
// Eshu Postgres and graph-backend schema DDL and exits.
//
// When invoked with --version or -v, it prints the embedded application
// version and exits before opening stores. With --postgres-migration-inventory,
// it prints an offline JSON inventory of embedded Postgres SQL variants and
// exits before telemetry or store setup. Otherwise the binary opens Postgres
// through the runtime config helpers, applies unrecorded fact-store, queue,
// content, and audit migrations via postgres.ApplyBootstrap, then
// opens the configured graph backend (Neo4j or NornicDB) and applies the
// schema bootstrap through graph.EnsureSchemaWithBackendStrict. When the
// Postgres graph-schema marker is missing for NornicDB, the binary first
// inspects SHOW CONSTRAINTS and SHOW INDEXES and adopts the existing schema
// if every expected object is already present. When only some NornicDB objects
// are missing, the inspected existing objects are skipped before DDL reaches
// the backend, so an additive migration applies only its missing delta. Graph DDL statements run under
// a per-statement deadline so startup failures name the stuck schema phase
// instead of waiting for the outer Kubernetes or Compose deadline. On Neo4j,
// after the DDL (or a complete adoption) and before the marker, it runs the
// migration-owned data steps: the infra search key backfill, the Module
// import_key migration, and the Repository normalized_remote_url backfill
// (#12263), each resumable so a failed run leaves the marker unset. After every
// graph statement succeeds, Postgres records the backend/schema fingerprint so
// preserved-volume restarts can skip already-applied graph DDL. Postgres
// migration receipts let later runs skip completed SQL; an untracked existing
// database must replay the migration history once before that benefit applies.
// Right after the Postgres schema applies, run also backfills the
// collector_instances projection as the owner role
// (postgres.BackfillCollectorInstanceProjections, #11755): the migration 254
// fence admits this role, so it projects the legacy public-advisory-owned rows
// no contracted coordinator can, and it fails closed with a non-zero exit when a
// row is still suppressed because the role is not the owner.
package main
