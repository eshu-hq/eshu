// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package store owns the Postgres FactStore: batched fact writes, generation
// loads, kind-filtered reads, active-generation forwarding, fleet-load
// coalescing, identity-epoch cache wiring, and thin delegation to facts/cicd
// and facts/ssmhost.
//
// FactStore persists envelopes into fact_records with owner-guarded upserts,
// loads one generation or a delta-chain union, and pages kind-filtered reads
// at the shared 500-row bound. Active-generation readers forward to
// facts/active through Env. Concurrent fleet-wide repository and SLSA loads
// share one in-process pass and retain nothing after the flight finishes.
// Missing database handles, missing delta bases, safety-cap overflow, and
// refused delta bases fail closed.
//
// Transaction wrappers that reach reducer fact writers carry QueryFactOwners
// in their owning packages (aws/drift, containerimage, serviceevidence, and
// supply/winners). A new db.Transaction wrapper must be listed by the owner
// probe tests or those tests fail.
//
// This package is a storage leaf: it imports Postgres leaf helpers, facts,
// contracts, and telemetry, and never imports the parent storage/postgres
// package.
package store
