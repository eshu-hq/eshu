// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package ingestion owns the Postgres ingestion persistence surface: scope
// and generation lifecycle commits, unchanged-generation skip and replay
// detection, destructive-successor guards, claim-plane fencing, public-advisory
// generation authority, scope catalog and retirement queries, generation
// freshness checks, IaC reachability materialization, deferred relationship
// maintenance backfills, targeted and epoch reopen waves, producer-activation
// settlement, and config-state drift catch-up/enqueue helpers.
//
// `IngestionStore` is the root storage handle over `db.ExecQueryer` (with
// optional `db.Beginner` support for transactional maintenance and activation
// workflows). Callers construct handles with `NewIngestionStore` or
// `NewIngestionStoreWithMaintenanceConfig`. Pure helper subclusters live in
// leaf subpackages under `ingestion/reopen`, `ingestion/advisory`, and
// `ingestion/activation`; shared SQL and count helpers shared with root
// `storage/postgres` live in `internal/pgshared`, `facts/keys`, `facts/streaming`,
// and `phase`. This package never imports root `storage/postgres`.
package ingestion
