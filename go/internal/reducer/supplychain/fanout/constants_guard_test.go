// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout

import "testing"

// TestFanOutChunkAndHolderCapsArePinned guards the fan-out bounding constants
// (#10408 L4, #10564 H): the holder lookup runs one statement per
// fanOutHolderReadChunk ids and one claim reopens at most 256 holders, so a
// re-key wave stays bounded no matter how many members a merge or split
// names. The origin stamp carries at most one 200-id CVE chunk, which keeps
// the stamp comparable by string prefix. Any change to these numbers changes
// the number of holder-read statements, the size of a continuation drain,
// and the stamp shape, so it needs its own proof.
func TestFanOutChunkAndHolderCapsArePinned(t *testing.T) {
	t.Parallel()

	if fanOutCVEChunk != 200 {
		t.Fatalf("fanOutCVEChunk = %d, want 200: the origin stamp carries at most one 200-id CVE chunk", fanOutCVEChunk)
	}
	if FanOutHolderReadChunk != 5 {
		t.Fatalf("fanOutHolderReadChunk = %d, want 5: a holder lookup chunk carries at most 5 ids per statement", FanOutHolderReadChunk)
	}
	if FanOutHolderCap != 256 {
		t.Fatalf("fanOutHolderCap = %d, want 256: one claim reopens at most 256 holders and carries the rest", FanOutHolderCap)
	}
	if FanOutHolderHotMassRows != 10000 {
		t.Fatalf("fanOutHolderHotMassRows = %d, want 10000: an id over ~1/7 of the 67k-row timed-out mass runs alone", FanOutHolderHotMassRows)
	}
	if FanOutHolderReadParallelism != 4 {
		t.Fatalf("fanOutHolderReadParallelism = %d, want 4: split statements overlap I/O waits within pool-safe bounds", FanOutHolderReadParallelism)
	}
	if FanOutOriginCVEIDCap != 200 {
		t.Fatalf("FanOutOriginCVEIDCap = %d, want 200: the stamp carries at most one 200-id CVE chunk", FanOutOriginCVEIDCap)
	}
	if FanOutOriginCVEIDCap != fanOutCVEChunk {
		t.Fatalf("FanOutOriginCVEIDCap = %d, fanOutCVEChunk = %d: the stamp cap must stay one CVE chunk", FanOutOriginCVEIDCap, fanOutCVEChunk)
	}
	if HolderMassProbeCap != FanOutHolderHotMassRows+1 {
		t.Fatalf("HolderMassProbeCap = %d, want fanOutHolderHotMassRows+1: the probe reports at most one row over the hot threshold, so a hot id stays hot with a bounded count", HolderMassProbeCap)
	}
	if HolderMassProbeFillToCapRows != 100 {
		t.Fatalf("HolderMassProbeFillToCapRows = %d, want 100: the #10681 S2 theory proof measured K=100 at 98-196 ms cold; any other K needs its own proof", HolderMassProbeFillToCapRows)
	}
	if HolderMassProbeFillToCapRows >= FanOutHolderHotMassRows {
		t.Fatalf("HolderMassProbeFillToCapRows = %d, want far under fanOutHolderHotMassRows = %d: the fill must only saturate cold-banded member counts, never exact hot ones", HolderMassProbeFillToCapRows, FanOutHolderHotMassRows)
	}
	if HolderKeyRangeMassGate != 3000 {
		t.Fatalf("HolderKeyRangeMassGate = %d, want 3000: the largest comfortably-passing shim singleton mass (6006 rows at 0.13 s warm) halved for margin; the old 78435 admitted a mid-band whose shipped statement breaches the 2 s bar", HolderKeyRangeMassGate)
	}
	if HolderKeyRangeMassGate <= HolderMassProbeFillToCapRows {
		t.Fatalf("HolderKeyRangeMassGate = %d, want over HolderMassProbeFillToCapRows = %d: the gate decides on routing masses the probe re-resolves exactly, so it must clear the probe's exact-reporting band or even tiny ids range", HolderKeyRangeMassGate, HolderMassProbeFillToCapRows)
	}
}
