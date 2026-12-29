// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"slices"
	"sort"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// The holder-list helpers the fan-out and the manifest marker share: the
// continuation list a claim carries, the capped batch split, and the sorted
// set operations. Split out of fanout.go to keep that file under the repo's
// 500-line cap.

// PayloadKeyFanOutSBOMRemaining is the work-item payload key holding the
// sorted subset of fanout_remaining that came from SBOM-product holder
// discovery (#11743), so continuation claims keep prefiltering and reopening
// those scopes with the unbounded sentinel stamp (["*"]).
const PayloadKeyFanOutSBOMRemaining = contractsupply.PayloadKeyFanOutSBOMRemaining

// fanOutStringListPayload decodes a sorted, de-duplicated string list stored
// under key on the intent payload (round-tripped through JSON as []any).
func fanOutStringListPayload(intent reducercontract.Intent, key string) []string {
	var raw []string
	switch list := intent.Payload[key].(type) {
	case []string:
		raw = list
	case []any:
		for _, item := range list {
			if id, ok := item.(string); ok && id != "" {
				raw = append(raw, id)
			}
		}
	}
	return UnionSortedStrings(nil, raw)
}

// FanOutRemaining returns the continuation list stored on the intent's item,
// sorted and de-duplicated. The payload round-trips through JSON, so the list
// arrives as []any.
func FanOutRemaining(intent reducercontract.Intent) []string {
	return fanOutStringListPayload(intent, PayloadKeyFanOutRemaining)
}

// FanOutSBOMRemaining returns the SBOM-product subset of the continuation list
// stored on the intent's item (#11743), sorted and de-duplicated.
func FanOutSBOMRemaining(intent reducercontract.Intent) []string {
	return fanOutStringListPayload(intent, PayloadKeyFanOutSBOMRemaining)
}

// IntersectSortedStringsWithSet returns the elements of sorted that appear in
// set, preserving order.
func IntersectSortedStringsWithSet(sorted []string, set map[string]struct{}) []string {
	if len(sorted) == 0 || len(set) == 0 {
		return nil
	}
	var out []string
	for _, id := range sorted {
		if _, ok := set[id]; ok {
			out = append(out, id)
		}
	}
	return out
}

// NextFanOutChunk splits a sorted holder list into the first limit holders and
// the rest.
func NextFanOutChunk(sorted []string, limit int) ([]string, []string) {
	if len(sorted) <= limit {
		return sorted, nil
	}
	return sorted[:limit], sorted[limit:]
}

// ChunkStrings splits values into slices of at most size, keeping order.
func ChunkStrings(values []string, size int) [][]string {
	if len(values) == 0 || size <= 0 {
		return nil
	}
	return slices.Collect(slices.Chunk(values, size))
}

// OverlapsStrings reports whether the sets a and b share an element. Both
// inputs are small stamp/derived sets, so a map probe is cheaper than a
// merge walk and needs no ordering precondition.
func OverlapsStrings(a, b []string) bool {
	set := make(map[string]struct{}, len(a))
	for _, id := range a {
		set[id] = struct{}{}
	}
	for _, id := range b {
		if _, ok := set[id]; ok {
			return true
		}
	}
	return false
}

// UnionSortedStrings returns the sorted, de-duplicated union of a and b with
// blanks dropped.
func UnionSortedStrings(a, b []string) []string {
	seen := make(map[string]struct{}, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, list := range [][]string{a, b} {
		for _, id := range list {
			if id == "" {
				continue
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}
