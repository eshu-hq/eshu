// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package finding defines the canonical supply-chain impact finding value
// model, priority scoring, detection-profile classification, missing-evidence
// rules, and retryable fan-out error primitives.
//
// SupplyChainImpactFinding is the shared domain record produced by impact
// evaluation, annotated by vulnerability suppression, and persisted by the
// transactional replace-set writer. Priority scoring, exploited-tier ranking,
// and precise versus comprehensive detection profiles operate purely on typed
// finding fields so evaluation, suppression, and persistence share one
// deterministic representation without cyclic imports.
package finding
