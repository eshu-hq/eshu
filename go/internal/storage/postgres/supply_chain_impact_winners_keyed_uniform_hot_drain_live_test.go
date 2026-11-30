// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"testing"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
)

// Uniform-hot drain acceptance for eshu-hq/eshu#11867 (re-enrolled as
// must-pass per #11868 once the TOP-1 40,000 scanned-copies default landed).
//
// Three legs run on one 56-identifier uniform-hot front (225 scanned copies
// per identifier, 12,600 scanned total):
//  1. Marker-absent initial fallback leg (Decision-3): tick1 runs before the
//     key-presence fill marker is stamped, proving fallback stays at the
//     10,000 scanned-copies default (45 admitted, 10,125 scanned,
//     truncated_by=scanned_copies).
//  2. Warm pre-lever churn leg (marker still absent, dirty=0 + 1,400 staging
//     inflow): proves pre-lever fallback stalls under churn (45 admitted,
//     dirty=11 remaining) and captures the apples-to-apples warm pre-lever
//     physical shared-buffer and wall rates on this runner.
//  3. Warm post-lever TOP-1 churn leg (marker complete, identical dirty=0 +
//     1,400 staging inflow): runs under the 40,000 TOP-1 default (strictly
//     one identifier per probe), drains all 56 identifiers to dirty depth 0
//     with no truncation, preserves exact winner parity, and beats the
//     pre-lever physical shared-buffer rate per admitted past
//     uniformHotLeverCostMargin (10%).
const (
	// uniformHotPreLeverAdmitted is the pinned pre-lever binding admission:
	// 45 idents at 225 scanned/ident against the 10k scanned-copies default
	// (44 fill 9,900, the 45th overshoots to 10,125).
	uniformHotPreLeverAdmitted = 45

	// uniformHotPreLeverWallPerAdmittedSecs is the re-pinned pre-lever warm
	// physical wall cost per admitted identifier on this fixture before the
	// #11867 lever landed (measured 2026-11-30 on disposable PostgreSQL 18.7
	// under -race for the warm post-inflow fallback tick collapsing 1,400
	// staging rows at 45 admitted: 0.1813s / 45 = 0.0040s/admitted; logged
	// alongside the hardware-independent pg_stat_database shared-buffer gate).
	uniformHotPreLeverWallPerAdmittedSecs = 0.0040
)

// uniformHotDBBlocks reads cumulative shared buffer hits + reads for the
// current disposable database after flushing backend stats so per-tick
// physical block deltas stay deterministic across fast and slow CI runners.
func uniformHotDBBlocks(t *testing.T, h *keyedHarness) int64 {
	t.Helper()
	h.exec(`SELECT pg_stat_force_next_flush()`)
	h.exec(`SELECT pg_stat_clear_snapshot()`)
	var hit, read int64
	if err := h.db.QueryRowContext(h.ctx,
		`SELECT blks_hit, blks_read FROM pg_stat_database WHERE datname = current_database()`).
		Scan(&hit, &read); err != nil {
		t.Fatalf("read pg_stat_database blocks: %v", err)
	}
	return hit + read
}

// TestSupplyChainImpactWinnersResweepUniformHotDrainAcceptanceLive is the
// #11867 must-pass drain acceptance (re-enrolled via #11868).
func TestSupplyChainImpactWinnersResweepUniformHotDrainAcceptanceLive(t *testing.T) {
	h := newKeyedHarness(t, "#11867 uniform-hot drain acceptance")
	if uniformHotScannedPerIdent != 225 {
		t.Fatalf("fixture density = %d scanned/ident, want 225 (>=200 copies/ident per ruling)", uniformHotScannedPerIdent)
	}
	const idents = 56
	seedStart := time.Now()
	seedUniformHotFront(h, "drain", idents)
	// Match production autovacuum (mirroring Shim B's measureUniformHotProbeBuffers):
	// a fresh disposable database lacks planner statistics and visibility-map bits,
	// without which the TOP-1 covering-index scan degrades to per-copy heap fetches.
	h.exec(`VACUUM (ANALYZE) supply_chain_impact_finding_supports`)
	t.Logf("drain: seeded %d idents (12600 scanned) in %.1fs", idents, time.Since(seedStart).Seconds())

	// Leg 1 (Decision-3): marker absent -> must run shipped fallback at 10,000.
	first := chunkedTick(h)
	t.Logf("tick1 (initial fallback): admitted=%d scanned=%d kept=%d variant=%s truncated=%s dirty=%d staging=%d",
		first.ChunkIdentifiers, first.ChunkScannedCopies, first.ChunkKeptRows,
		first.ProbeVariant, first.ChunkTruncatedBy, h.dirtyDepth(), h.stagingDepth())
	if first.ProbeVariant != supplychaincore.WinnersProbeVariantFallback {
		t.Errorf("tick1 probe variant = %q, want %q (marker absent: TOP-1 must never run on unfilled rows)",
			first.ProbeVariant, supplychaincore.WinnersProbeVariantFallback)
	}
	if first.ChunkIdentifiers != uniformHotPreLeverAdmitted || first.ChunkScannedCopies != 10125 {
		t.Fatalf("marker-absent fallback not binding at 10k: tick1 admitted=%d scanned=%d, want 45/10125",
			first.ChunkIdentifiers, first.ChunkScannedCopies)
	}
	if first.ChunkTruncatedBy != supplychaincore.WinnersChunkTruncatedByScannedCopies {
		t.Errorf("tick1 truncated by = %q, want %q (fallback must stop at the 10k scanned-copies budget)",
			first.ChunkTruncatedBy, supplychaincore.WinnersChunkTruncatedByScannedCopies)
	}
	// Drain the residual 11 idents so both churn legs start from dirty=0, staging=0.
	for h.pendingDepth() > 0 {
		chunkedTick(h)
	}

	// Leg 2 (apples-to-apples warm pre-lever baseline): sustained churn inflow
	// with marker still absent -> fallback stalls at 45 admitted, dirty=11.
	uniformHotBump(h, "drain", idents)
	h.exec(`VACUUM (ANALYZE) supply_chain_impact_finding_supports`)
	preBlksBefore := uniformHotDBBlocks(t, h)
	start := time.Now()
	pre := chunkedTick(h)
	preWall := time.Since(start)
	preBlks := uniformHotDBBlocks(t, h) - preBlksBefore
	t.Logf("tick2 (warm fallback baseline): admitted=%d scanned=%d kept=%d wall=%.4fs blks=%d variant=%s truncated=%s dirty=%d staging=%d",
		pre.ChunkIdentifiers, pre.ChunkScannedCopies, pre.ChunkKeptRows,
		preWall.Seconds(), preBlks, pre.ProbeVariant, pre.ChunkTruncatedBy, h.dirtyDepth(), h.stagingDepth())
	if pre.ProbeVariant != supplychaincore.WinnersProbeVariantFallback {
		t.Errorf("tick2 probe variant = %q, want %q (marker absent)", pre.ProbeVariant, supplychaincore.WinnersProbeVariantFallback)
	}
	if pre.ChunkIdentifiers != uniformHotPreLeverAdmitted || pre.ChunkScannedCopies != 10125 {
		t.Fatalf("warm fallback baseline not binding at 10k: admitted=%d scanned=%d, want 45/10125",
			pre.ChunkIdentifiers, pre.ChunkScannedCopies)
	}
	if pre.ChunkTruncatedBy != supplychaincore.WinnersChunkTruncatedByScannedCopies {
		t.Errorf("tick2 truncated by = %q, want %q", pre.ChunkTruncatedBy, supplychaincore.WinnersChunkTruncatedByScannedCopies)
	}
	if got := h.dirtyDepth(); got == 0 {
		t.Errorf("warm fallback baseline drained to 0 unexpectedly: want residual backlog under 10k default")
	}
	// Clear the residual 11 idents so the TOP-1 leg sees the exact same dirty=0 + 1,400 staging input.
	for h.pendingDepth() > 0 {
		chunkedTick(h)
	}

	// Leg 3 (#11867 lever): identical sustained churn inflow with fill marker
	// complete -> TOP-1 40,000 default drains all 56 identifiers 1-by-1.
	completeKeyPresenceFillMarkerForTop1(t, h)
	uniformHotBumpAt(h, "drain", idents, 2000)
	h.exec(`VACUUM (ANALYZE) supply_chain_impact_finding_supports`)
	postBlksBefore := uniformHotDBBlocks(t, h)
	start = time.Now()
	post := chunkedTick(h)
	postWall := time.Since(start)
	postBlks := uniformHotDBBlocks(t, h) - postBlksBefore
	t.Logf("tick3 (warm top1 lever): admitted=%d scanned=%d kept=%d wall=%.4fs blks=%d variant=%s truncated=%s dirty=%d staging=%d",
		post.ChunkIdentifiers, post.ChunkScannedCopies, post.ChunkKeptRows,
		postWall.Seconds(), postBlks, post.ProbeVariant, post.ChunkTruncatedBy, h.dirtyDepth(), h.stagingDepth())
	if post.ProbeVariant != supplychaincore.WinnersProbeVariantTop1 {
		t.Errorf("tick3 probe variant = %q, want %q (marker complete)", post.ProbeVariant, supplychaincore.WinnersProbeVariantTop1)
	}
	if post.ChunkIdentifiers != idents || post.ChunkScannedCopies != idents*uniformHotScannedPerIdent {
		t.Errorf("tick3 admitted=%d scanned=%d, want %d/%d (TOP-1 40k default must drain the full 56-ident front)",
			post.ChunkIdentifiers, post.ChunkScannedCopies, idents, idents*uniformHotScannedPerIdent)
	}
	if post.ChunkTruncatedBy != "" {
		t.Errorf("tick3 truncated by = %q, want %q (the draining tick consumed its whole window)", post.ChunkTruncatedBy, "")
	}
	if got := h.dirtyDepth(); got != 0 {
		t.Errorf("dirty depth after TOP-1 drain+inflow cycle = %d, want 0", got)
	}
	if got := h.stagingDepth(); got != 0 {
		t.Errorf("staging depth after TOP-1 drain+inflow cycle = %d, want 0", got)
	}
	h.assertParity("#11867 TOP-1 40k uniform-hot drain")

	// Physical rate check (Decision-6): admission must rise AND physical cost
	// per admitted must drop past the 10% uniformHotLeverCostMargin. Both
	// shared buffers/admitted (hardware-independent, deterministic on CI) and
	// wall/admitted (apples-to-apples warm pre vs post + pinned baseline) are
	// recorded; the deterministic shared-buffer rate gates CI without runner
	// CPU-jitter flakes.
	preBlksPerAdmitted := float64(preBlks) / float64(max(pre.ChunkIdentifiers, 1))
	postBlksPerAdmitted := float64(postBlks) / float64(max(post.ChunkIdentifiers, 1))
	preWallPerAdmitted := preWall.Seconds() / float64(max(pre.ChunkIdentifiers, 1))
	postWallPerAdmitted := postWall.Seconds() / float64(max(post.ChunkIdentifiers, 1))
	t.Logf("drain rate: pre-lever %d admitted at %.4fs/adm (pinned %.4fs/adm), %.1f blks/adm; post-lever %d admitted at %.4fs/adm, %.1f blks/adm (wall %.1f%%, blks %.1f%%)",
		pre.ChunkIdentifiers, preWallPerAdmitted, uniformHotPreLeverWallPerAdmittedSecs, preBlksPerAdmitted,
		post.ChunkIdentifiers, postWallPerAdmitted, postBlksPerAdmitted,
		(1-postWallPerAdmitted/preWallPerAdmitted)*100, (1-postBlksPerAdmitted/preBlksPerAdmitted)*100)
	if !uniformHotLeverAccepts(pre.ChunkIdentifiers, post.ChunkIdentifiers, preBlksPerAdmitted, postBlksPerAdmitted) {
		t.Errorf("no physical shared-buffer lever: admitted %d->%d, blks/admitted %.1f->%.1f (must beat 10%% margin)",
			pre.ChunkIdentifiers, post.ChunkIdentifiers, preBlksPerAdmitted, postBlksPerAdmitted)
	}
}
