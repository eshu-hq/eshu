// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package buildinfo exposes the application version injected at build time.
//
// Version is set via -ldflags during release builds and defaults to "dev" for
// source builds. AppVersion is the normalized accessor used by runtime, API,
// and MCP surfaces; explicit linker values win, then Go module build-info
// versions from go install ...@version, then "dev" for local source builds.
// PrintVersionFlag gives service binaries a shared early-exit path for
// --version and -v probes before they open datastores or telemetry providers;
// blank application names fall back to "eshu".
//
// Fixture (Refs #10981): go-only trigger-table proof marker; no behavior change.
//
// Symbols in this package alias github.com/eshu-hq/eshu-sdk/runtimecontract/buildinfo for core callers (eshu-sdk#143 AC3);
// behavior is owned by the SDK package with zero behavior change.
package buildinfo
