// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

// PayloadKeyZeroRefresh is the reducer intent payload key that marks a
// zero-refresh intent (#12436). The projector emits one for a lane when a
// complete, non-first generation of an eligible collector carries zero facts
// for that lane, so the reducer can prune read-model rows and graph topology
// left behind by the prior generation. The intent reuses the lane's normal
// Domain and EntityKey with an empty FactID, so it shares the fact-triggered
// intent's work_item_id; the two builders are mutually exclusive per
// generation.
const PayloadKeyZeroRefresh = "zero_refresh"

// IsZeroRefresh reports whether payload carries the zero-refresh marker. Only
// a boolean true counts: the queue round-trips the payload through JSON, which
// keeps a bool a bool, and any other value is treated as a fact-triggered
// intent so a malformed marker never skips work.
func IsZeroRefresh(payload map[string]any) bool {
	marker, ok := payload[PayloadKeyZeroRefresh].(bool)
	return ok && marker
}
