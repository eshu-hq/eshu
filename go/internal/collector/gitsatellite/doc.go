// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package gitsatellite implements the pure-Go host client for the out-of-tree
// Git repository collector satellite (`eshu-collector-git-satellite`) over the
// collector-sdk/v1alpha4 NDJSON streaming wire protocol.
//
// Readiness verification (`Client.VerifyReadiness`) executes
// `<binary> version --json`, fails closed unless `protocol_version` equals
// `collector-sdk/v1alpha4` and `content_policy_digest` matches
// `contentpolicy.DefaultContentStorePathPatternDigest` (Arbiter Fork 1.3), and
// returns optional advertised `Capabilities` (such as
// `CapabilityIncrementalDelta`).
//
// Collection streaming (`Client.StreamRepository`) spawns `<binary> collect`
// with an explicit allowlisted child environment (forwarding only safe
// operational variables and never parent secrets such as git, database, or
// graph credentials), passes the typed request and any optional credentials
// strictly over stdin JSON (never argv, never process environment, never
// logged), reads NDJSON frames incrementally via `collector/stream.Read` with
// `ExpectedClaim` and `collector.NewStreamValidator`, aborts fail-closed with
// `ErrMissingDeltaIncremental` if `req.DeltaIncremental` is true and a streamed
// delta `repository` fact omits `delta_incremental == true`, and streams
// converted `facts.Envelope` records directly onto
// `collector.CollectedGeneration` without buffering the full fact stream in
// memory.
//
// Failures that belong to one repository (a terminal result, a missing
// terminal, oversized or invalid frame after the first frame, or a non-zero
// exit after streaming started) are returned as `*RepositoryCollectionError`,
// which opts into `collector.QuarantinableError`. Spawn and readiness
// failures, context cancellation, `ErrMissingDeltaIncremental`, and retryable
// results are never quarantinable. Captured stderr keeps a head and a rolling
// tail, redacted line by line before it is stored, so the failing last line
// survives long runs without leaking a secret at the discard edge.
//
// When invoked by `go/internal/collector/githost`, the host prepares the local
// repository workspace first and passes `RepoPath` directly so the satellite
// snapshots the local tree without needing remote clone credentials.
//
// Full and delta Git generations emit one unconditional
// rationale-materialization follow-up after their content-entity facts so
// empty-rationale generations still retract stale EXPLAINS edges.
package gitsatellite
