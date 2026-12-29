// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package handlers constructs the reducer's domain handler groups, read-model
// and graph projectors, admission decision writers, cross-scope readiness
// stores, secrets/IAM and SSM host adapters, and status-summary writer.
//
// Callers in go/internal/app/reducer assemble reducer.DefaultHandlers from
// these builders while graph writers and endpoint-presence pairs are passed in
// from go/internal/app/reducer/graph.
package handlers
