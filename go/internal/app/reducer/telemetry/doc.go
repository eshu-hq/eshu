// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package telemetry wires the reducer's OpenTelemetry observable gauges,
// background Postgres and graph snapshot refreshers, standby queue observer
// reader, active-worker executor counter, and waiting-set-aside auditor.
//
// Scrapes serve cached snapshot values refreshed asynchronously on background
// goroutines so Prometheus scrapes never touch Postgres or Neo4j synchronously.
package telemetry
