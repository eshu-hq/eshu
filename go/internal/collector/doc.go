// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package collector owns the seam every Eshu collector kind plugs into.
//
// It defines Source, Committer, Service, and CollectedGeneration — the contract
// a collector implements to hand facts to durable commit — plus the claimed-work
// machinery (ClaimedService, ClaimedCommitter, StateClaimedCommitter and the
// GenerationStateWriter a source sets to commit collector-owned state with its
// generation, ClaimedSource) that roughly
// fifteen collector kinds share, the fair claim dispatcher, generation
// dead-letter records and replay completion, and the retryable-failure
// classification collectors report through.
//
// The package deliberately does NOT implement any one collector. The git
// repository collector lives in the gitrepo subpackage; cloud, registry, and
// runtime collectors live in their own subpackages beside it. Graph projection
// and query-time truth belong to the downstream projector, reducer, storage,
// and query packages.
//
// Collection is best-effort over remote and local filesystems. Callers must
// handle partial snapshots, discovery skips, webhook-triggered refreshes, claim
// fencing, collector generation dead-letter records/replay completion, and
// batch-drain hooks explicitly. Empty-batch drain hooks are opt-in for callers
// that need empty configured shards to participate in a cross-process barrier.
// Claim-aware collection copies hosted tenant boundaries from workflow work
// items into commit mutations so storage can fence fact persistence.
// ClaimedService bounds each background heartbeat RPC, enforces a local
// lease-expiry watchdog, retries transient non-fenced errors while the lease
// remains valid, and cancels the active claim context with ErrClaimLeaseLost
// immediately on fencing or local lease expiry (#12854).
//
// The scannercomponent subpackage owns the scanner vocabulary and the
// component-admission contract after the #8878 in-tree scanner removal. The
// execution half (claim input, analyzers, runners, retry/dead-letter
// payloads, the claim loop) was removed from eshu in #9741. It now lives in
// eshu-hq/eshu-scanner-worker, which builds and attests the images (#8878 box 10
// stays open until the re-pin is deployed). This tree never executes an
// analyzer while reducers keep finding truth ownership.
package collector
