// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

import (
	"encoding/json"
	"fmt"
	"sort"
)

// FanOutStampJSON marshals a reopen stamp. It is the one stamp shape every
// writer of fanout_origin uses, so the store and the queue-side reader can
// never disagree about the keys. The cves key is present only when the origin
// names CVE ids: an enqueued first pass stamps no set and always runs full,
// and a reopen that names no ids does the same. The fencing-token key is
// present only when the origin names a positive token, so token-less stamps
// stay byte-identical to before.
func FanOutStampJSON(origin FanOutOrigin) ([]byte, error) {
	stamp := map[string]any{
		"scope_id":      origin.SourceScopeID,
		"generation_id": origin.SourceGenerationID,
		"intent_id":     origin.SourceIntentID,
	}
	if len(origin.CVEIDs) > 0 {
		stamp[FanOutStampCVEKey] = origin.CVEIDs
	}
	if origin.FencingToken > 0 {
		stamp[FanOutStampFencingTokenKey] = origin.FencingToken
	}
	stamped, err := json.Marshal(stamp)
	if err != nil {
		return nil, fmt.Errorf("marshal fan-out origin stamp: %w", err)
	}
	return stamped, nil
}

// CapFanOutStampCVEIDs sorts and de-duplicates ids for a stamp, replacing an
// over-cap set with the sentinel alone. The empty set stays empty: a reopen
// that names no CVE ids runs a full pass, it does not clear anything. The
// store applies it at the write boundary too, so every stamp writer shares
// the one canonical shape.
func CapFanOutStampCVEIDs(ids []string) []string {
	set := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id == "" {
			continue
		}
		set[id] = struct{}{}
	}
	if len(set) > FanOutOriginCVEIDCap {
		return []string{FanOutStampSentinel}
	}
	out := make([]string, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// FanOutStampFencingTokenKey is the stamp key carrying the origin pass's
// fencing token (#11613 PR1). The token orders passes by when they began
// reading evidence, so a holder watermark can compare pass recency without
// wall times. The key is additive: stamps written before it existed, and
// token-less origins (manifest markers, the retraction in-transaction
// reopen), carry no key, and absent reads as unset (never skip). The token is
// also the arrival witness for the stamp-seen fences (the replay-flag clear
// and the stamp consume): they compare it exactly, except in a pass that
// derived nothing in the stamped set, which may ignore it (#11757,
// decideReplayClear).
const FanOutStampFencingTokenKey = "fencing_token"

// FanOutOrigin names the pass that caused a reopen.
type FanOutOrigin struct {
	SourceScopeID      string
	SourceGenerationID string
	SourceIntentID     string
	// CVEIDs are the sorted, de-duplicated, capped lookup ids the committing
	// pass fanned out for (#9740, #10408): member-expanded changed ids plus
	// the touched group set. A holder the fan-out's row read returned carries
	// only the read chunks that returned it (#11974); every other holder
	// carries the whole set. Empty on stamps written before the set existed
	// and on enqueued first passes, which always run full. Above
	// FanOutOriginCVEIDCap the stamp carries only FanOutStampSentinel. The
	// field and wire key keep their CVE names for rolling-upgrade
	// compatibility; the set has carried advisory and member ids since #10408.
	CVEIDs []string
	// FencingToken is the origin pass's evidence-read token (#11613). The
	// stamp carries it only when positive; zero (manifest markers, the
	// retraction in-transaction reopen, old binaries) writes no key, and
	// absent reads as unset so the shadow predicate fails closed.
	FencingToken int64
	// Stage2B1Backfill marks holder reopens triggered by Stage 2B-1 backfill
	// dirty triggers so the reopened fact_work_items payload keeps
	// "stage2b1_backfill": true until completion.
	Stage2B1Backfill bool
}

// FanOutOriginCVEIDCap bounds the CVE ids one stamp carries, so a widely
// shared CVE does not bloat every reopened item's payload. It is deliberately
// wider than one holder-read statement (fanOutHolderReadChunk): the stamp
// names the whole change the pass fanned out, and the handler re-chunks it
// into bounded statements on the next drain.
const FanOutOriginCVEIDCap = 200
