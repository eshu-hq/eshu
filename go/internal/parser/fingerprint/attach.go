// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fingerprint

import (
	"time"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	fpcontract "github.com/eshu-hq/eshu-sdk/parsercontract/fingerprint"
)

// Attach fingerprints one function body node and sets the fpcontract.Key*
// entity metadata on item. It returns "" when attached, otherwise the skip
// reason (fpcontract.ReasonBelowFloor, fpcontract.ReasonHasError,
// fpcontract.ReasonNoBody). hasError must report whether the file's parse
// tree contains an error: error graphs are excluded per the #6834 verdict.
// Bodies below fpcontract.MinTokenCount leave no keys. Exact-only tiers set
// KeyExact and KeyTokenCount without renamed or sketch.
func Attach(lang string, hasError bool, body *tree_sitter.Node, src []byte, item map[string]any, stats *fpcontract.Stats) string {
	start := time.Now()
	if body == nil {
		stats.Record(fpcontract.ReasonNoBody, 0)
		return fpcontract.ReasonNoBody
	}
	if hasError {
		stats.Record(fpcontract.ReasonHasError, 0)
		return fpcontract.ReasonHasError
	}
	res := FingerprintBody(lang, body, src)
	return attachResult(res, item, stats, start)
}

// AttachBodies attaches the fingerprint of several body nodes' concatenated
// leaf stream (issue #6865: every defining equation of a Haskell function
// feeds one fingerprint) and sets the fpcontract.Key* entity metadata on item.
// Skip reasons mirror Attach; a nil or empty list records the no-body skip.
// The per-result tail is shared with Attach, so one body attaches exactly as
// FingerprintBody.
func AttachBodies(lang string, hasError bool, bodies []*tree_sitter.Node, src []byte, item map[string]any, stats *fpcontract.Stats) string {
	start := time.Now()
	if len(bodies) == 0 {
		stats.Record(fpcontract.ReasonNoBody, 0)
		return fpcontract.ReasonNoBody
	}
	if hasError {
		stats.Record(fpcontract.ReasonHasError, 0)
		return fpcontract.ReasonHasError
	}
	return attachResult(FingerprintBodies(lang, bodies, src), item, stats, start)
}

// attachResult applies one fingerprint result to item or records its
// below-floor skip, sharing the emission tail between Attach and
// AttachBodies.
func attachResult(res *fpcontract.Result, item map[string]any, stats *fpcontract.Stats, start time.Time) string {
	if res.TokenCount < fpcontract.MinTokenCount {
		stats.Record(fpcontract.ReasonBelowFloor, time.Since(start))
		return fpcontract.ReasonBelowFloor
	}
	item[fpcontract.KeyExact] = res.Exact
	item[fpcontract.KeyTokenCount] = res.TokenCount
	if res.RenamedSupported {
		item[fpcontract.KeyRenamed] = res.Renamed
		item[fpcontract.KeySketch] = fpcontract.EncodeSketch(res.Sketch)
		item[fpcontract.KeyShingles] = fpcontract.EncodeShingles(res.Shingles)
	}
	stats.Record("", time.Since(start))
	return ""
}
