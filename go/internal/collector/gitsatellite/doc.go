// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package gitsatellite implements the pure-Go host client for the out-of-tree
// Git repository collector satellite (`eshu-collector-git-satellite`) over the
// collector-sdk/v1alpha4 NDJSON streaming wire protocol.
//
// Readiness verification (`Client.VerifyReadiness`) executes
// `<binary> version --json` and fails closed unless `protocol_version` equals
// `collector-sdk/v1alpha4` and `content_policy_digest` matches
// `contentpolicy.DefaultContentStorePathPatternDigest` (Arbiter Fork 1.3).
//
// Collection streaming (`Client.StreamRepository`) spawns `<binary> collect`,
// passes the typed request and any credentials strictly over stdin JSON (never
// argv, never process environment, never logged), reads NDJSON frames
// incrementally via `collector/stream.Read` with `ExpectedClaim` and
// `collector.NewStreamValidator`, and streams converted `facts.Envelope`
// records directly onto `collector.CollectedGeneration` without buffering the
// full fact stream in memory.
package gitsatellite
