// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Command eshu-e2e runs the self-contained end-to-end integration test suite
// for Eshu.
//
// It verifies a digest-pinned corpus built from curated Git repository
// fixtures, producer-verified SDK fixturepack payloads, and seeded synthetic
// GCP cloud data; starts isolated Postgres and Neo4j containers (or connects
// to external service containers under -no-docker); runs bootstrap-index,
// direct fact ingestion, projector and reducer queue drains, and live
// eshu-api, eshu-mcp, and eshu-cli verification; and asserts drains, graph
// truth, query parity, and wall-time budget against a committed snapshot.
package main
