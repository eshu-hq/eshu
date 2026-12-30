// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package claimplane holds the HTTP claim-plane RPC clients used to talk to
// the workflow control plane (eshu-hq/eshu#13636): claim-next/heartbeat
// lifecycles, fact-commit delivery, control reads, and observe reporting.
//
// The clients are thin transport adapters over the workflowv1 protocol:
// ClaimPlaneClient owns the claim lifecycle (claim next, heartbeat, release),
// the commit-facts client delivers bounded fact bytes with idempotency keys
// and planned-ID checks, the read client serves coordinator status snapshots,
// and the control client covers coordinator control calls. ClaimPlaneErrorCode
// classifies transport and protocol failures into a closed code set so
// callers retry on retryable codes and fail closed on the rest. Claim
// redaction keeps credential and tenant material out of logged payloads.
//
// The package never owns claim state: leases, fencing, and durable mutation
// stay in the workflow control plane and storage. Callers pass explicit
// base URLs and http.Clients (NewClaimPlaneClient,
// NewClaimPlaneClientFromEnv); there is no global client.
package claimplane
