// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package main runs the eshu-core-api binary, the headless core lifecycle and
// commit-intake service.
//
// The binary opens bounded Postgres and telemetry only (no Neo4j read driver,
// no HTTP query mux). At startup it runs admin bootstrap seeding and optional
// declarative identity-provider reconciliation, starts the background OIDC
// active-session refresh worker when configured, optionally listens on
// ESHU_COMMIT_LISTEN (e.g. :8089) for POST /workflow.v1/CommitClaimFacts, and
// serves only GET /health, GET /readyz (Postgres ping), and /metrics on --addr
// (default :8080). All HTTP query, auth, ask, CLI-support, and
// service-intelligence routes live in the eshu-api satellite.
//
// One-way no-loop invariant: this binary takes no --core-base-url flag and
// never dials any API backend.
package main
