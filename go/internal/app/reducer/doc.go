// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package reducer composes and runs the eshu-reducer runtime.
//
// Run boots OTEL telemetry, installs the production invariant violation
// reporter, opens Postgres and Neo4j adapters, assembles the reducer.Service
// from its domain subpackages (graph, handlers, maintenance, telemetry, and
// build-tagged ifa), mounts the hosted admin/status server via
// app.NewHostedWithStatusServer, and manages graceful startup and shutdown of
// background maintenance loops and gauge refreshers.
//
// go/cmd/reducer is a thin entrypoint that handles --version and delegates
// directly to Run.
package reducer
