// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incidentfinding

import (
	"context"
	"sync"
	"testing"
)

// fakeKeys is an in-memory KeyStore keyed by finding key.
type fakeKeys struct {
	mu   sync.Mutex
	rows map[string][]IncidentEvidence
}

func newFakeKeys() *fakeKeys { return &fakeKeys{rows: map[string][]IncidentEvidence{}} }

// ReplaceIncidentKeys swaps one scope generation's rows, like the SQL store.
func (f *fakeKeys) ReplaceIncidentKeys(_ context.Context, scopeID, generationID string, rows []KeyRow) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for key, incs := range f.rows {
		kept := incs[:0]
		for _, inc := range incs {
			if inc.ScopeID != scopeID || inc.GenerationID != generationID {
				kept = append(kept, inc)
			}
		}
		f.rows[key] = kept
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

// fakeFindings is a FindingIndex over a mutable candidate pool, so tests can
// land a finding after its incident.
type fakeFindings struct {
	mu   sync.Mutex
	pool []FindingCandidate
}

// CandidatesForIncident returns the whole pool; Match does the narrowing.
func (f *fakeFindings) CandidatesForIncident(_ context.Context, _ IncidentEvidence, _ []string) ([]FindingCandidate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]FindingCandidate(nil), f.pool...), nil
}

// add lands one finding in the pool.
func (f *fakeFindings) add(c FindingCandidate) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pool = append(f.pool, c)
}

// fakeWriter applies the claim protocol in memory: a write lands only while
// its claim is the stored one, mirroring the Cypher guard.
type fakeWriter struct {
	mu     sync.Mutex
	claims map[string]string
	edges  map[string][]Edge
}

func newFakeWriter() *fakeWriter {
	return &fakeWriter{claims: map[string]string{}, edges: map[string][]Edge{}}
}

// ClaimIncidentFinding stamps claim on every set's incident.
func (w *fakeWriter) ClaimIncidentFinding(_ context.Context, sets []IncidentSet, claim string) (ClaimResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, s := range sets {
		w.claims[s.IncidentUID] = claim
	}
	return ClaimResult{Claimed: len(sets), Counted: true}, nil
}

// WriteIncidentFinding replaces each still-claimed incident's full set and
// releases the claim, counting rows the claim still held.
func (w *fakeWriter) WriteIncidentFinding(_ context.Context, sets []IncidentSet, claim string) (WriteStats, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	released := 0
	for _, s := range sets {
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
	for _, s := range sets {
		if w.claims[s.IncidentUID] == claim {
			delete(w.claims, s.IncidentUID)
		}
	}
	return nil
}

// edgesFor returns the stored set of one incident.
func (w *fakeWriter) edgesFor(uid string) []Edge {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]Edge(nil), w.edges[uid]...)
}

// newTestProjector wires the fakes into a Projector.
func newTestProjector() (*Projector, *fakeFindings, *fakeWriter) {
	findings := &fakeFindings{}
	writer := newFakeWriter()
	return &Projector{Keys: newFakeKeys(), Findings: findings, Writer: writer}, findings, writer
}

// TestProjectorFindingFirstThenIncident proves the incident-side caller
// links when the finding already exists.
func TestProjectorFindingFirstThenIncident(t *testing.T) {
	t.Parallel()
	p, findings, writer := newTestProjector()
	findings.add(testFinding())
	inc := testIncident()
	if err := p.ReconcileIncidents(context.Background(), inc.ScopeID, inc.GenerationID, []IncidentEvidence{inc}); err != nil {
		t.Fatal(err)
	}
	if got := writer.edgesFor(inc.IncidentUID); len(got) != 1 {
		t.Fatalf("edges = %v, want one", got)
	}
}

// TestProjectorIncidentFirstThenFinding proves the finding-side caller links
// a finding that lands after its incident, through the side table.
func TestProjectorIncidentFirstThenFinding(t *testing.T) {
	t.Parallel()
	p, findings, writer := newTestProjector()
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

// TestProjectorReplayRetractsStaleEdge proves a replay whose incident no
// longer names the finding writes the empty set, retracting the old edge.
func TestProjectorReplayRetractsStaleEdge(t *testing.T) {
	t.Parallel()
	p, findings, writer := newTestProjector()
	findings.add(testFinding())
	inc := testIncident()
	ctx := context.Background()
	if err := p.ReconcileIncidents(ctx, inc.ScopeID, inc.GenerationID, []IncidentEvidence{inc}); err != nil {
		t.Fatal(err)
	}
	inc.AlertKey = "checkout-5xx"
	inc.Title = "Checkout high 5xx rate"
	inc.GenerationID = "gen-2"
	if err := p.ReconcileIncidents(ctx, inc.ScopeID, inc.GenerationID, []IncidentEvidence{inc}); err != nil {
		t.Fatal(err)
	}
	if got := writer.edgesFor(inc.IncidentUID); len(got) != 0 {
		t.Fatalf("edges after replay = %v, want retracted", got)
	}
}

// TestProjectorConcurrentCallersConverge races both callers on one incident;
// the final set must be the matched set, with no lost or duplicate edge.
func TestProjectorConcurrentCallersConverge(t *testing.T) {
	t.Parallel()
	p, findings, writer := newTestProjector()
	findings.add(testFinding())
	inc := testIncident()
	ctx := context.Background()
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = p.ReconcileIncidents(ctx, inc.ScopeID, inc.GenerationID, []IncidentEvidence{inc})
		}()
		go func() {
			defer wg.Done()
			_ = p.ReconcileFindings(ctx, []FindingCandidate{testFinding()})
		}()
	}
	wg.Wait()
	if err := p.ReconcileIncidents(ctx, inc.ScopeID, inc.GenerationID, []IncidentEvidence{inc}); err != nil {
		t.Fatal(err)
	}
	got := writer.edgesFor(inc.IncidentUID)
	if len(got) != 1 || got[0].FindingUID != testFinding().FindingUID {
		t.Fatalf("edges = %v, want exactly the matched edge", got)
	}
}
