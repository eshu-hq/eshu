// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package commitfacts holds the extension-host HTTP layer that commits
// claimed facts to the claim plane (eshu-hq/eshu#13636), evicted from
// go/internal/collector/extensionhost: the commit-claim-facts handler,
// router, admission policy, error classification, and claim-plane dialing.
//
// CommitHandler validates bounded result bytes, planned IDs, fenced
// committers, and scope mirroring before delivering facts; the router binds
// it to the protocol route table and the admission policy decides which
// generations may commit. DialClaimPlane shares one HTTP client per base
// URL. The package owns no collection, scheduling, or durable claim state:
// the parent extensionhost package owns the Source lifecycle and the claim
// plane owns fencing and storage.
package commitfacts
