// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package main builds the eshu-reducer binary entrypoint.
//
// When invoked with --version or -v, it prints the embedded application
// version and exits before runtime setup. Otherwise it delegates directly to
// go/internal/app/reducer.Run, which composes the reducer runtime across its
// graph, handlers, maintenance, telemetry, and build-tagged ifa subpackages.
//
// See OPERATIONS.md and background-maintenance.md for operational runbooks and
// shutdown guarantees, and go/internal/app/reducer for service wiring details.
package main
