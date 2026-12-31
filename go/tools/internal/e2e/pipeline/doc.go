// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package pipeline orchestrates the full end-to-end Eshu runtime pipeline:
// resolving or building core and pinned satellite binaries, running
// bootstrap-index over staged repositories, driving digest-verified SDK
// fixturepack and synthetic GCP facts through concurrentreplay.Driver,
// draining ingester and reducer workers to terminal state, and serving live
// eshu-api and eshu-mcp endpoints for query and CLI parity verification.
package pipeline
