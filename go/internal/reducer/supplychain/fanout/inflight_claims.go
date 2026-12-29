// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout

import (
	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
)

// InFlightClaim is one claimed or running findings item of another scope,
// named by its claim (#10972 D4b). ClaimedAt is the item's last_attempt_at:
// every claim of an item writes a strictly greater value
// (reducer_queue_claim_query.go, reducer_queue_batch_query.go), and a heartbeat
// or an acknowledgement only fences on it, so two reads that return the same
// (ScopeID, ClaimedAt) saw the same claim. A zero ClaimedAt is a claim with no
// recorded identity; it never matches, so such an item is always flagged.
type InFlightClaim = contractsupply.InFlightClaim

// InFlightClaimReader is the claim-identity form of the in-flight read
// (#10972 D4b). A findings pass reads the in-flight set twice: once when its
// evidence load ends (set A) and again at fan-out (set B). It flags only the
// claims in both sets. A claim in B that is not in A was made after the
// source's load ended, so that pass loads its own evidence later and sees every
// fact the source saw; flagging it would only rerun it. Both reads leave out
// manifest markers and use the holder-read statement timeout.
type InFlightClaimReader = contractsupply.InFlightClaimReader

// FanOutOutcomeInFlightNarrowed defines a supply-chain domain constant in the fanout package.
const

// fanOutOutcomeInFlightNarrowed counts claims in set B that set A did not
// hold: claimed after the source's load ended, so not flagged.
FanOutOutcomeInFlightNarrowed = "in_flight_narrowed"

// FanOutOutcomeInFlightKept defines a supply-chain domain constant in the fanout package.
const

// fanOutOutcomeInFlightKept counts claims in both sets: flagged.
FanOutOutcomeInFlightKept = "in_flight_kept"

// FanOutOutcomeInFlightEarlyReadFailed defines a supply-chain domain constant in the fanout package.
const

// fanOutOutcomeInFlightEarlyReadFailed counts claims flagged because the
// load-end read failed or timed out, so no claim could be proven new.
FanOutOutcomeInFlightEarlyReadFailed = "in_flight_early_read_failed"

// FanOutOutcomeInFlightEarlyReadSkipped defines a supply-chain domain constant in the fanout package.
const

// fanOutOutcomeInFlightEarlyReadSkipped counts claims flagged by a pass
// that took no load-end read (a one-hop rerun).
FanOutOutcomeInFlightEarlyReadSkipped = "in_flight_early_read_skipped"
