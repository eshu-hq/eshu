// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package tfstate wraps canonical/terraform statement-free parts into
// executable cypher.Statement slices, exposes Terraform state ownership and
// config-match resolver helpers, records TRACKS_STATE skip telemetry, and runs
// the two-step external-module MATCHES_STATE Bolt read protocol.
package tfstate
