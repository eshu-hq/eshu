// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package scope defines durable identity and generation lifecycle for source
// scopes ingested by Eshu collectors.
//
// IngestionScope captures the bounded source-local identity (repository,
// account, region, cluster, state snapshot, documentation source, container
// registry repository, PagerDuty account, or event trigger). ScopeGeneration
// captures one observed snapshot and tracks the pending -> active ->
// (superseded | completed | failed) lifecycle through an explicit transition
// table. Validation rejects unknown statuses, blank identifiers, zero
// timestamps, and forbidden transitions. Scanner-worker scopes represent
// bounded security analyzer work and keep resource-heavy scanning separate from
// reducer-owned truth. Semantic-extraction collector identity marks optional
// model-assisted provenance and must not be treated as deterministic graph
// truth or carry provider keys, raw prompts, or provider responses in scope
// identifiers. Terraform state helpers create stable state-snapshot scopes from
// backend kind plus locator hash, while generation identity carries state serial
// and lineage so serial changes do not rewrite the scope boundary.
// The state-snapshot scope hash MUST agree with terraformstate.ScopeLocatorHash
// byte-for-byte; the drift resolver join breaks if the two diverge (issue
// #203).
// FullReconcileState is the value the git reconciliation sweep decides on: the
// newest activated full generation and the newest full generation of any
// status for one scope, filled by the Postgres ingestion store.
// DeltaSyncBaseline is what a git delta sync diffs from (#8780): the active
// commit, which a delta records as its #7319 fence commit, and the newest
// activated full's commit, the union base its cumulative changed set is
// diffed from (ScopeGeneration.DeltaUnionBaseCommitSHA).
// UncoveredProjectionWriter is a generation that started writing the graph,
// never activated, and is not covered by a later activated full generation
// (#7389); the git collector forces a full snapshot while one exists.
// AllCollectorKinds enumerates every collector kind in a stable order and is the
// single source of truth for tooling that must cover the full collector fleet
// (readiness reports, promotion proofs, fleet hygiene); adding a collector means
// updating that one list.
//
// Symbols in this package alias github.com/eshu-hq/eshu-sdk/runtimecontract/scope for core callers (eshu-sdk#143 AC3);
// behavior is owned by the SDK package with zero behavior change.
package scope
