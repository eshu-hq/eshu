// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package obligation settles the exact-generation activation obligations
// ProjectorQueue.Ack writes (#7584).
//
// [Runner] workers claim one obligation at a time through [Store], call the
// [Maintainer] port only when the generation's own backward-evidence phase
// is missing, and finalize; one worker per process also runs a bounded
// catch-up page, a bounded prune and the census gauges each cycle. The
// production maintainer is postgres.ActivationMaintainer, the
// partition-scoped pass on the obligation's own (scope, generation), wired
// by cmd/reducer when ESHU_ACTIVATION_OBLIGATION_CONSUMER_ENABLED is true;
// whole-corpus maintenance is a test control arm and bootstrap-index path only.
// A maintainer answers [ErrInapplicable] when no repository maps to the owed
// partition (the row retires inapplicable) or a [HoldError] built by [Hold]
// (closure_too_deep, or fact_load_budget_exceeded when the owed partition's
// own fact load breached its budget and was parked without a phase or memo
// row, #11536): held at lease cadence (default 30m interim until a
// corpus-scale targeted p99 measurement lands), counted under its reason, while
// catalog churn proceeds on the current catalog without whole-corpus refusal.
package obligation
