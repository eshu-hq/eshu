// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package evidence defines the supply-chain impact fact-loading contracts,
// active-evidence filter builders, provenance expansion bounds, envelope/byte
// budget trackers, and Stage 2B catalog/asset key extractors.
//
// EvidenceLoader coordinates repository, manifest-dependency, OS-package, SSM
// host, Go/Python/JVM reachability, and asset-dirty-trigger reads while
// enforcing per-pass envelope and retained-payload byte budgets and recording
// rounds-cut frontier diagnostics when expansion stops at the round cap.
package evidence
