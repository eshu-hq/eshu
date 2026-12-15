// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incidentfinding

import (
	"context"
	"sync"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type fenceKey struct {
	scopeID      string
	generationID string
}

// fakeKeys is an in-memory KeyStore keyed by finding key, matching the
// production SQL store: scope-wide replace fenced by active generation.
type fakeKeys struct {
	mu           sync.Mutex
	rows         map[string][]IncidentEvidence
	activeGen    map[string]string
	replaceErr   error
	lookupErr    error
	replaceCalls int
}

func newFakeKeys() *fakeKeys {
	return &fakeKeys{
		rows:      map[string][]IncidentEvidence{},
		activeGen: map[string]string{},
	}
}

func (f *fakeKeys) setActiveGeneration(scopeID, generationID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.activeGen[scopeID] = generationID
}

// ReplaceIncidentKeys swaps one scope's current rows, rejecting superseded
// generations when activeGen records a different active generation.
func (f *fakeKeys) ReplaceIncidentKeys(_ context.Context, scopeID, generationID string, rows []KeyRow) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replaceCalls++
	if f.replaceErr != nil {
		return f.replaceErr
	}
	if active := f.activeGen[scopeID]; active != "" && active != generationID {
		return nil
	}
	for key, incs := range f.rows {
		kept := incs[:0]
		for _, inc := range incs {
			if inc.ScopeID != scopeID {
				kept = append(kept, inc)
			}
		}
		if len(kept) == 0 {
			delete(f.rows, key)
		} else {
			f.rows[key] = kept
		}
	}
	for _, row := range rows {
		f.rows[row.FindingKey] = append(f.rows[row.FindingKey], row.Incident)
	}
	return nil
}

// IncidentsForFindingKeys returns the distinct incidents behind keys.
func (f *fakeKeys) IncidentsForFindingKeys(_ context.Context, keys []string) ([]IncidentEvidence, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.lookupErr != nil {
		return nil, f.lookupErr
	}
	seen := map[string]struct{}{}
	var out []IncidentEvidence
	for _, k := range keys {
		for _, inc := range f.rows[k] {
			if _, dup := seen[inc.IncidentUID]; dup {
				continue
			}
			seen[inc.IncidentUID] = struct{}{}
			out = append(out, inc)
		}
	}
	return out, nil
}

// fakeFindings is a FindingIndex over a mutable candidate pool, with optional
// hook and error injection for interleaving and error-path tests.
type fakeFindings struct {
	mu      sync.Mutex
	pool    []FindingCandidate
	err     error
	calls   int
	onAfter func()
}

func (f *fakeFindings) CandidatesForIncident(_ context.Context, _ IncidentEvidence, _ []string) ([]FindingCandidate, error) {
	f.mu.Lock()
	f.calls++
	err := f.err
	out := append([]FindingCandidate(nil), f.pool...)
	hook := f.onAfter
	f.onAfter = nil
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (f *fakeFindings) add(c FindingCandidate) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pool = append(f.pool, c)
}

func (f *fakeFindings) clear() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pool = nil
}

// fakeWriter applies the real claim AND (ScopeID, GenerationID) fence protocol
// in memory, mirroring the Neo4j Cypher guard.
type fakeWriter struct {
	mu           sync.Mutex
	fences       map[string]fenceKey
	claims       map[string]string
	edges        map[string][]Edge
	claimErr     error
	writeErr     error
	releaseErr   error
	releaseCalls int
	writeCalls   int
}

func newFakeWriter() *fakeWriter {
	return &fakeWriter{
		fences: map[string]fenceKey{},
		claims: map[string]string{},
		edges:  map[string][]Edge{},
	}
}

func (w *fakeWriter) setNodeFence(uid, scopeID, generationID string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.fences[uid] = fenceKey{scopeID: scopeID, generationID: generationID}
}

// ClaimIncidentFinding stamps claim only on incidents whose stored node
// matches the exact (ScopeID, GenerationID) fence.
func (w *fakeWriter) ClaimIncidentFinding(_ context.Context, sets []IncidentSet, claim string) (ClaimResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.claimErr != nil {
		return ClaimResult{}, w.claimErr
	}
	claimed := 0
	for _, s := range sets {
		f, exists := w.fences[s.IncidentUID]
		if !exists || f.scopeID != s.ScopeID || f.generationID != s.GenerationID {
			continue
		}
		w.claims[s.IncidentUID] = claim
		claimed++
	}
	return ClaimResult{Claimed: claimed, Counted: true}, nil
}

// WriteIncidentFinding replaces each still-fenced, still-claimed incident's
// full set and releases the claim, counting rows whose claim was still held.
func (w *fakeWriter) WriteIncidentFinding(_ context.Context, sets []IncidentSet, claim string) (WriteStats, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.writeCalls++
	if w.writeErr != nil {
		return WriteStats{}, w.writeErr
	}
	released := 0
	for _, s := range sets {
		f, exists := w.fences[s.IncidentUID]
		if !exists || f.scopeID != s.ScopeID || f.generationID != s.GenerationID {
			continue
		}
		if w.claims[s.IncidentUID] != claim {
			continue
		}
		w.edges[s.IncidentUID] = append([]Edge(nil), s.Edges...)
		delete(w.claims, s.IncidentUID)
		released++
	}
	return WriteStats{Released: released, Counted: true}, nil
}

// ReleaseIncidentFinding clears claim where it is still held.
func (w *fakeWriter) ReleaseIncidentFinding(_ context.Context, sets []IncidentSet, claim string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.releaseCalls++
	if w.releaseErr != nil {
		return w.releaseErr
	}
	for _, s := range sets {
		if w.claims[s.IncidentUID] == claim {
			delete(w.claims, s.IncidentUID)
		}
	}
	return nil
}

func (w *fakeWriter) edgesFor(uid string) []Edge {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]Edge(nil), w.edges[uid]...)
}

func newTestProjector() (*Projector, *fakeKeys, *fakeFindings, *fakeWriter) {
	keys := newFakeKeys()
	findings := &fakeFindings{}
	writer := newFakeWriter()
	inc := testIncident()
	writer.setNodeFence(inc.IncidentUID, inc.ScopeID, inc.GenerationID)
	return &Projector{Keys: keys, Findings: findings, Writer: writer}, keys, findings, writer
}

func newTestInstruments(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(mp.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	return inst, reader
}

func readBridgeCounters(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	out := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_graph_bridge_writes_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				var fam, outcome string
				for _, kv := range dp.Attributes.ToSlice() {
					switch string(kv.Key) {
					case "family":
						fam = kv.Value.AsString()
					case "outcome":
						outcome = kv.Value.AsString()
					}
				}
				if fam == Family {
					out[outcome] += dp.Value
				}
			}
		}
	}
	return out
}

func TestProjectorFindingFirstThenIncident(t *testing.T) {
	t.Parallel()
	p, _, findings, writer := newTestProjector()
	findings.add(testFinding())
	inc := testIncident()
	if err := p.ReconcileIncidents(context.Background(), inc.ScopeID, inc.GenerationID, []IncidentEvidence{inc}); err != nil {
		t.Fatal(err)
	}
	if got := writer.edgesFor(inc.IncidentUID); len(got) != 1 {
		t.Fatalf("edges = %v, want one", got)
	}
}

func TestProjectorIncidentFirstThenFinding(t *testing.T) {
	t.Parallel()
	p, _, findings, writer := newTestProjector()
	inc := testIncident()
	if err := p.ReconcileIncidents(context.Background(), inc.ScopeID, inc.GenerationID, []IncidentEvidence{inc}); err != nil {
		t.Fatal(err)
	}
	if got := writer.edgesFor(inc.IncidentUID); len(got) != 0 {
		t.Fatalf("edges before finding = %v, want none", got)
	}
	findings.add(testFinding())
	if err := p.ReconcileFindings(context.Background(), []FindingCandidate{testFinding()}); err != nil {
		t.Fatal(err)
	}
	if got := writer.edgesFor(inc.IncidentUID); len(got) != 1 {
		t.Fatalf("edges after finding = %v, want one", got)
	}
}

func TestProjectorReplayRetractsStaleEdgeAndClearsOldGenerationKeys(t *testing.T) {
	t.Parallel()
	p, keys, findings, writer := newTestProjector()
	findings.add(testFinding())
	inc := testIncident()
	ctx := context.Background()
	if err := p.ReconcileIncidents(ctx, inc.ScopeID, inc.GenerationID, []IncidentEvidence{inc}); err != nil {
		t.Fatal(err)
	}
	inc.AlertKey = "checkout-5xx"
	inc.Title = "Checkout high 5xx rate"
	inc.GenerationID = "gen-2"
	writer.setNodeFence(inc.IncidentUID, inc.ScopeID, inc.GenerationID)
	keys.setActiveGeneration(inc.ScopeID, inc.GenerationID)
	if err := p.ReconcileIncidents(ctx, inc.ScopeID, inc.GenerationID, []IncidentEvidence{inc}); err != nil {
		t.Fatal(err)
	}
	if got := writer.edgesFor(inc.IncidentUID); len(got) != 0 {
		t.Fatalf("edges after replay = %v, want retracted", got)
	}
	// Prior-generation key must be gone from the key store.
	remaining, err := keys.IncidentsForFindingKeys(ctx, FindingKeys(testFinding()))
	if err != nil || len(remaining) != 0 {
		t.Fatalf("stale gen-1 keys still present: %+v err=%v", remaining, err)
	}
}

// TestProjectorConcurrentCallersConverge races both callers on one incident
// with checked goroutine errors and NO post-Wait repair call.
func TestProjectorConcurrentCallersConverge(t *testing.T) {
	t.Parallel()
	p, _, findings, writer := newTestProjector()
	findings.add(testFinding())
	inc := testIncident()
	ctx := context.Background()
	errs := make(chan error, 32)
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := p.ReconcileIncidents(ctx, inc.ScopeID, inc.GenerationID, []IncidentEvidence{inc}); err != nil {
				errs <- err
			}
		}()
		go func() {
			defer wg.Done()
			if err := p.ReconcileFindings(ctx, []FindingCandidate{testFinding()}); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent caller error: %v", err)
	}
	got := writer.edgesFor(inc.IncidentUID)
	if len(got) != 1 || got[0].FindingUID != testFinding().FindingUID {
		t.Fatalf("edges = %v, want exactly the matched edge without post-wait repair", got)
	}
}
