// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package cleanup removes reducer-owned value-flow evidence from older
// generations beside the normal reducer intent loop (issue #6061). [Runner]
// scans active repository-scope generations through [CurrentGenerationReader]
// and retracts stale taint and interproc evidence for every generation that
// is no longer current, either through the direct retractor ports
// ([TaintStaleEvidenceRetractor], [InterprocStaleEvidenceRetractor])
// or, when a projected-node/edge ledger is wired, through the anchored
// by-UIDs delete path that also prunes the ledger.
//
// The reducer tree imports this package as cleanup, naming Runner/
// RunnerConfig/CurrentGeneration/TaintStaleEvidenceRetractor/
// InterprocStaleEvidenceRetractor directly (#6626 value-flow lane retired
// the value-flow stanza of the reducer root's compat surface). The runner's
// Service.startSideRunners wiring test stays in root with its own minimal
// fakes (Go test files cannot share unexported symbols across a package
// boundary).
//
// Dependency rule: from the reducer tree this package imports only the
// shared tier (sharedintent) and the sibling leaf code/taint (for its
// evidence writer/ledger ports and evidence-source constants); outside it,
// the telemetry package and the standard library. It never imports the
// reducer root.
//
// Lease claims and releases each run on a context that survives shutdown
// cancellation, bounded at 10s, so a stalled database can delay shutdown
// by up to 20s (10s claim + 10s release; #12560). ReleasePartitionLease
// begins its transaction on the release context, so its COMMIT is bounded
// too. Every claim error is followed by an owner-scoped release, because
// a claim can commit before it errors.
package cleanup
