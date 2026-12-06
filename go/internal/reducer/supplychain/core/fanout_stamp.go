// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// FanOutStampCVEKey is the fanout_origin stamp key carrying the sorted,
// de-duplicated CVE ids the committing pass changed (#9740). A stamped pass
// compares the CVEs it derived with this set after its writer commit and
// before its acknowledgement: disjoint means the flagged change cannot affect
// what it wrote, so it clears its replay flag instead of rerunning.
const FanOutStampCVEKey = "cves"

// FanOutStampSentinel stands in for the whole changed set when it exceeds
// FanOutOriginCVEIDCap. A sentinel stamp always reruns: no pass may prove
// itself disjoint from an unbounded change.
const FanOutStampSentinel = "*"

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

// FanOutOriginCVEIDCap bounds the CVE ids one stamp carries, so a widely
// shared CVE does not bloat every reopened item's payload. It is deliberately
// wider than one holder-read statement (fanOutHolderReadChunk): the stamp
// names the whole change the pass fanned out, and the handler re-chunks it
// into bounded statements on the next drain.
const FanOutOriginCVEIDCap = fanOutCVEChunk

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

// fanOutHolderOrigin picks one holder's reopen origin: an SBOM-product
// holder takes the sentinel origin, a holder with chunk evidence takes its
// narrowed stamp (#11974), and every other holder takes the full origin.
// The boolean reports whether the narrowed stamp actually narrows stampOut,
// for the fanout_stamp_narrowed signal.
func fanOutHolderOrigin(origin, sbomOrigin FanOutOrigin, holder string, sbomSet map[string]struct{}, narrowed map[string][]string, stampOut []string) (FanOutOrigin, bool) {
	if _, isSBOM := sbomSet[holder]; isSBOM {
		return sbomOrigin, false
	}
	if stamp, ok := narrowed[holder]; ok {
		holderOrigin := origin
		holderOrigin.CVEIDs = stamp
		return holderOrigin, !slices.Equal(stamp, stampOut)
	}
	return origin, false
}

// fanOutStampCVEIDs parses the stamped CVE set out of an intent's payload.
// The queue stores the stamp as map[string]any with a []any id list; a stamp
// without the key, or with any other shape, parses as no set, never an error,
// so a corrupt stamp fails closed to a full pass and a rerun.
func fanOutStampCVEIDs(intent reducercontract.Intent) []string {
	stamp, ok := intent.Payload[PayloadKeyFanOutOrigin].(map[string]any)
	if !ok {
		return nil
	}
	raw, ok := stamp[FanOutStampCVEKey].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, id := range raw {
		if s, ok := id.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

// fanOutStampSentinel reports whether the stamped set is the unbounded marker.
func fanOutStampSentinel(cveIDs []string) bool {
	for _, id := range cveIDs {
		if id == FanOutStampSentinel {
			return true
		}
	}
	return false
}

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
	return json.Marshal(stamp)
}

// fanOutStampFencingToken reads the origin pass's fencing token out of a
// decoded stamp (the bare map FanOutStampJSON emits). A stamp without the
// key, or with any other shape, reads as unset (zero), so a corrupt or
// pre-token stamp fails closed to a full pass and a rerun, never to a
// coerced skip.
func fanOutStampFencingToken(stamp map[string]any) int64 {
	switch token := stamp[FanOutStampFencingTokenKey].(type) {
	case float64:
		if token > 0 && token == float64(int64(token)) {
			return int64(token)
		}
	case int64:
		if token > 0 {
			return token
		}
	case int:
		if token > 0 {
			return int64(token)
		}
	}
	return 0
}

// replayClear is a pass's one decision about its replay-flag clear and its
// stamp consume (#9740, #11757). The handler makes it once, after the writer
// commit, and the same value feeds both statements, so they cannot disagree
// about which stamp is "the one seen".
type replayClear struct {
	// attempt is true when the pass proved its rewrite clear of the change
	// that flagged it, so it may clear its replay flag.
	attempt bool
	// ignoreToken is true only when the proof was disjointness: the pass
	// derived none of the seen stamp's CVE ids. Both stamp-seen fences then
	// compare the stamp without its fencing token. Otherwise they compare it
	// exactly, token included.
	ignoreToken bool
}

// decideReplayClear decides whether the pass proved its rewrite clear of the
// change that flagged it, and how the stamp-seen fences compare the stamp.
//
// A scoped pass (#9779) proved it by construction: it re-derived exactly the
// stamped set under the evidence it loaded. The fencing token is then the
// only witness of a change that landed during the pass: a source pass of the
// same identity that commits a real change while this pass runs merges its
// own token into the stamp and nothing else (#11613). So a scoped pass
// compares exactly, and that arrival makes it rerun.
//
// Any other stamped pass proves it by disjointness: none of the CVE ids it
// derived (every row it wrote plus retracted copies) is in the stamp. Such a
// pass derived nothing in the stamped set, so the token, the arrival witness
// of a change to that set, cannot name a change to what it wrote. It
// compares without the token, and a rerun of the same origin that moved only
// the token no longer makes a long unrelated holder rerun in full (#11757).
//
// A stamp without a set, the sentinel, a truncated load, or an overlap does
// not clear: those fail closed to a rerun, because a partial load may have
// missed the flagged change. The caller attempts the clear only when no
// continuation debt rides to the next claim.
func decideReplayClear(write SupplyChainImpactWriteResult, stampCVEs []string, seen map[string]any) replayClear {
	if seen == nil || len(stampCVEs) == 0 || fanOutStampSentinel(stampCVEs) || !write.EvidenceComplete {
		return replayClear{}
	}
	if len(write.ScopedCVEIDs) > 0 {
		return replayClear{attempt: true}
	}
	derived := unionSortedStrings(write.DerivedCVEIDs, write.SuppressionCVEIDs)
	if overlapsStrings(derived, stampCVEs) {
		return replayClear{}
	}
	return replayClear{attempt: true, ignoreToken: true}
}

// stampCompareMode names how the stamp-seen fences compared the stamp, for
// the fan-out span's stamp_compare attribute.
func stampCompareMode(ignoreToken bool) string {
	if ignoreToken {
		return "ignore_token"
	}
	return "exact"
}

// clearReplayFlag clears the pass's replay flag when decision says the pass
// proved its rewrite clear of the change that flagged it. The clear compares
// the stamp the way decision says; a newer stamp turns it into a no-op and
// the pass reruns.
func (h SupplyChainImpactHandler) clearReplayFlag(
	ctx context.Context,
	intent reducercontract.Intent,
	decision replayClear,
	seen map[string]any,
) (bool, error) {
	if h.FanOut == nil || !decision.attempt {
		return false, nil
	}
	cleared, err := h.FanOut.ClearReplayFlagIfStampSeen(ctx, intent, seen, decision.ignoreToken)
	if err != nil {
		return false, fanOutError{fmt.Errorf("clear supply chain impact replay flag: %w", err)}
	}
	return cleared, nil
}
