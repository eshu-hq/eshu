// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package decode

// QuarantinedFact records one fact a batch extractor could not decode because
// its payload was missing a required field (an input_invalid decode failure).
// The extractor skips it (still projecting every valid fact in the batch) and
// returns it so the handler can emit a visible, per-fact dead-letter — a metric
// increment plus a structured error log naming the fact and field — rather than
// failing the whole intent or silently dropping the fact.
type QuarantinedFact struct {
	// FactID is the durable fact identifier of the malformed fact, so an
	// operator can locate the exact fact in fact_records.
	FactID string
	// FactKind is the malformed fact's kind.
	FactKind string
	// Field is the required payload key that was absent or null.
	Field string
	// Classification is the decode classification (always input_invalid for a
	// quarantined fact; a non-input_invalid error is never quarantined — it is
	// returned fatally by PartitionDecodeFailures).
	Classification string
}
