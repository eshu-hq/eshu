// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package claim is the remote claimed-service client seam for the
// extension-host extraction (eshu-hq/eshu#8877, #9381).
//
// It speaks the merged workflow.v1 protocol table from eshu-hq/eshu-workflow:
// claim via ClaimNext, commit via ValidateAndPinClaimForCommit plus the
// claim-lifecycle operations, and live producer-grant re-read via a
// GrantReader. No core implementation handle crosses this boundary: no
// Postgres, graph, queue, lease, reducer, API, MCP, or workflow-store
// handle.
//
// The eshu-workflow module is pinned at its published v0.2.0 tag in
// go/go.mod. go/cmd/collector-component-extension/cutover.go imports this
// package directly behind the default-off ESHU_EXTENSIONHOST_CUTOVER_ENABLED
// gate: when disabled, the in-tree production wiring (extensionhost.Source,
// ClaimedService, buildClaimedService) remains unchanged; when enabled,
// buildRemoteCutover binds Client behind Cutover and service.go routes
// live-grant re-read (ReadLiveGrants) through it while enabled claim and
// commit-fence traffic runs on go/internal/collector/claim/store. Cutover's
// grant-decision methods are exercised by the cmd tests; its claim and commit
// methods are exercised by this package's wiring_test.go.
package claim
