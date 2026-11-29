// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
)

// scopedWriteRecorder records the scoped CVE set of every write one scope's
// pass makes, so a test can prove the pass it parked ran scoped.
type scopedWriteRecorder struct {
	inner  supplychaincore.SupplyChainImpactWriter
	scope  string
	mu     sync.Mutex
	scoped [][]string
}

func (r *scopedWriteRecorder) WriteSupplyChainImpactFindings(ctx context.Context, w supplychaincore.SupplyChainImpactWrite) (supplychaincore.SupplyChainImpactWriteResult, error) {
	if w.ScopeID == r.scope {
		r.mu.Lock()
		r.scoped = append(r.scoped, append([]string(nil), w.ScopedCVEIDs...))
		r.mu.Unlock()
	}
	return r.inner.WriteSupplyChainImpactFindings(ctx, w)
}

// reopenOutcomeRecorder records the outcome of every reopen of one holder.
type reopenOutcomeRecorder struct {
	supplychaincore.SupplyChainImpactFanOut
	holder   string
	mu       sync.Mutex
	outcomes []supplychaincore.FanOutOutcome
}

func (r *reopenOutcomeRecorder) ReopenHolderDetailed(ctx context.Context, holder string, origin supplychaincore.FanOutOrigin) (supplychaincore.FanOutReopen, error) {
	reopen, err := r.SupplyChainImpactFanOut.ReopenHolderDetailed(ctx, holder, origin)
	if err == nil && holder == r.holder {
		r.mu.Lock()
		r.outcomes = append(r.outcomes, reopen.Outcome)
		r.mu.Unlock()
	}
	return reopen, err
}

// TestScopedHolderRerunsAfterASameIdentitySourceChangeLive is the A-A proof
// of the #11757 ruling. A scoped one-hop holder pass of the CVE claims with
// the stamp {source, generation, intent, [CVE], t1} and parks at its writer,
// its evidence already loaded. The same source item then commits a real
// change to the CVE (the status flips back), so its in-flight reopen of the
// holder flags it again with a stamp that differs from the seen one only in
// the fencing token. A scoped pass clears its flag by construction, so the
// token is the only witness of that change: the stamp-seen fences must
// compare it, the holder must rerun, and its copy must end at the last status.
func TestScopedHolderRerunsAfterASameIdentitySourceChangeLive(t *testing.T) {
	c := newConvergence(t, false)
	c.drain()
	// The rejection reopens the settled holder with a scoped stamp.
	c.rejectSource()
	holder := c.raceClaim(convergenceHolder)
	stamp, ok := holder.Payload[supplychaincore.PayloadKeyFanOutOrigin].(map[string]any)
	if !ok {
		t.Fatalf("holder payload = %v, want the source's stamp", holder.Payload)
	}
	if stamp["scope_id"] != convergenceSource {
		t.Fatalf("holder stamp = %v, want the source's", stamp)
	}

	recorder := &scopedWriteRecorder{inner: c.handler.Writer, scope: convergenceHolder}
	writer := c.handler.Writer
	c.handler.Writer = recorder
	pass := c.startGatedPass(holder)
	c.handler.Writer = writer

	// The same source item commits a real change while the holder is parked.
	reopens := &reopenOutcomeRecorder{SupplyChainImpactFanOut: c.fanOut, holder: convergenceHolder}
	c.handler.FanOut = reopens
	c.setSourceStatus("Analyzed")
	c.rerun(convergenceSource)
	src := c.raceClaim(convergenceSource)
	if src.IntentID != stamp["intent_id"] || src.GenerationID != stamp["generation_id"] {
		t.Fatalf("source item %s at %s, want the stamped identity %v", src.IntentID, src.GenerationID, stamp)
	}
	result, err := c.handler.Handle(c.ctx, src)
	if err != nil {
		t.Fatalf("source handle: %v", err)
	}
	if err := c.queue.Ack(c.ctx, src, result); err != nil {
		t.Fatalf("source ack: %v", err)
	}
	c.handler.FanOut = c.fanOut
	if len(reopens.outcomes) != 1 || reopens.outcomes[0] != supplychaincore.FanOutReplayFlagged {
		t.Fatalf("source reopens of the parked holder = %v, want one replay_flagged", reopens.outcomes)
	}

	pass.finish()
	if len(recorder.scoped) != 1 || len(recorder.scoped[0]) != 1 || recorder.scoped[0][0] != convergenceCVE {
		t.Fatalf("parked holder writes = %v, want one scoped write of [%s]", recorder.scoped, convergenceCVE)
	}
	c.handled = nil
	c.drain()
	holderRuns := 0
	for _, entry := range c.handled {
		if strings.HasPrefix(entry, convergenceHolder+"#") {
			holderRuns++
		}
	}
	if holderRuns < 1 {
		t.Fatalf("handled after release = %v, want the holder to rerun: its scoped pass derived its copy before the source's change", c.handled)
	}
	c.wantCopies(map[string]string{convergenceSource: "active", convergenceHolder: "active"})
}
