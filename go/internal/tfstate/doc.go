// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package tfstate defines the host-owned Terraform state backend and
// discovery contract: backend kinds and state keys, backend configuration
// evaluation, discovery candidates and resolution, candidate planning
// identity, and the locator hashes that join state-side and config-side
// drift evidence.
//
// The package is host-owned core logic: the workflow coordinator, the
// tfstate planner, drift-overlay storage, and the git backend-warning path
// import it, and it carries no collector runtime, state-file parser, or
// provider client code. Raw state collection runs in the satellite
// collector, which meets the host through facts and the versioned intake
// contract, never through a Go import. The locator hash formulas are
// durable identity: ScopeLocatorHash must stay byte-aligned with
// scope.NewTerraformStateSnapshotScope or the drift join silently rejects
// every intent (issue #203).
package tfstate
