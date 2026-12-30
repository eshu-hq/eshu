// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package testkit holds shared test doubles and Bolt live-test harness helpers
// for storage/cypher packages. It depends only on the root cypher contracts,
// the Neo4j driver, and the Go testing package, so every leaf writer package
// under storage/cypher/** can share one recording executor, no-op benchmark
// executor, and live Bolt runner without duplicating test harness files.
package testkit
