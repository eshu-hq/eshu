// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package claimplane holds the HTTP claim-plane RPC clients used to talk to
// the workflow control plane: claim-next/heartbeat lifecycles, fact-commit
// delivery, control reads, and observe reporting.
//
// The clients are thin transport adapters over the workflowv1 protocol:
// ClaimPlaneClient owns the claim lifecycle (claim next, heartbeat, release),
// the commit-facts client delivers bounded fact bytes with idempotency keys
// (carried for wire symmetry; the generation is the retry key) and planned-ID
// checks, the read client serves coordinator status snapshots and env/URL
// constructors, and the control client covers coordinator control calls.
// ClaimPlaneErrorCode returns the decoded workflow.v1 envelope code (or ""
// for transport, decode, and non-envelope errors), while ClaimPlaneOutcome
// (claim_plane_observe.go) defines the closed outcome classification set.
// claim_redaction.go enforces the bounded [a-z0-9_] (<= 64 char) token rule
// on ClaimMutation.FailureOperation rather than redacting logged payloads.
//
// The package never owns claim state: leases, fencing, and durable mutation
// stay in the workflow control plane and storage. Callers pass explicit
// base URLs and http.Clients (NewClaimPlaneClient,
// NewClaimPlaneClientFromEnv); there is no global client.
package claimplane
