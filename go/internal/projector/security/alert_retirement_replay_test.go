// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	projectorsecurity "github.com/eshu-hq/eshu/go/internal/projector/security"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	reducersecurityalert "github.com/eshu-hq/eshu/go/internal/reducer/security/alert"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/readmodel"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/scope/org/shard"
	pgsupply "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
)

// replayAlertLoader serves facts for the current generation in-process.
type replayAlertLoader struct {
	mu         sync.RWMutex
	scopeFacts []facts.Envelope
}

func (l *replayAlertLoader) setFacts(envs []facts.Envelope) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.scopeFacts = append([]facts.Envelope(nil), envs...)
}

func (l *replayAlertLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return append([]facts.Envelope(nil), l.scopeFacts...), nil
}

func (l *replayAlertLoader) ListFactsByKind(_ context.Context, _, _ string, kinds []string) ([]facts.Envelope, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	var out []facts.Envelope
	for _, env := range l.scopeFacts {
		if slices.Contains(kinds, env.FactKind) {
			out = append(out, env)
		}
	}
	return out, nil
}

type noopReconciliationWriter struct{}

func (noopReconciliationWriter) WriteSecurityAlertReconciliations(
	context.Context,
	reducersecurityalert.SecurityAlertReconciliationWrite,
) (reducersecurityalert.SecurityAlertReconciliationWriteResult, error) {
	return reducersecurityalert.SecurityAlertReconciliationWriteResult{}, nil
}

// fencedScanningStore mirrors pgsupply.Store's per-scope active-generation and
// retirement freshness_hint fence in memory so the producer-to-consumer replay
// and contention proof runs hermetically under -race without a live database.
type fencedScanningStore struct {
	mu              sync.Mutex
	activeGen       map[string]string
	freshnessByGen  map[string]string
	alertsByScope   map[string]map[string]pgsupply.ScanningAlert
	coverageByScope map[string]map[string]pgsupply.ScanningAlertCoverage
}

func newFencedScanningStore() *fencedScanningStore {
	return &fencedScanningStore{
		activeGen:       map[string]string{},
		freshnessByGen:  map[string]string{},
		alertsByScope:   map[string]map[string]pgsupply.ScanningAlert{},
		coverageByScope: map[string]map[string]pgsupply.ScanningAlertCoverage{},
	}
}

func (s *fencedScanningStore) activateGeneration(scopeID, genID, freshnessHint string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.activeGen[scopeID] = genID
	s.freshnessByGen[genID] = freshnessHint
}

func (s *fencedScanningStore) counts(scopeID string) (alerts, coverage int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.alertsByScope[scopeID]), len(s.coverageByScope[scopeID])
}

func (s *fencedScanningStore) ReplaceSBOMComponents(context.Context, pgsupply.SBOMComponentWrite) (pgsupply.WriteResult, error) {
	return pgsupply.WriteResult{}, nil
}

func (s *fencedScanningStore) UpsertCICD(context.Context, pgsupply.CICDWrite) (pgsupply.WriteResult, error) {
	return pgsupply.WriteResult{}, nil
}

func (s *fencedScanningStore) UpsertScanningAlerts(_ context.Context, write pgsupply.ScanningAlertWrite) (pgsupply.WriteResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeGen[write.ScopeID] != write.GenerationID {
		return pgsupply.WriteResult{Superseded: true}, nil
	}
	if s.alertsByScope[write.ScopeID] == nil {
		s.alertsByScope[write.ScopeID] = map[string]pgsupply.ScanningAlert{}
	}
	for _, a := range write.Alerts {
		s.alertsByScope[write.ScopeID][a.AlertKey] = a
	}
	if s.coverageByScope[write.ScopeID] == nil {
		s.coverageByScope[write.ScopeID] = map[string]pgsupply.ScanningAlertCoverage{}
	}
	for _, c := range write.Coverage {
		s.coverageByScope[write.ScopeID][c.AlertKind+":"+c.Provider] = c
	}
	return pgsupply.WriteResult{
		Tables: map[string]pgsupply.TableResult{
			pgsupply.TableSecurityScanningAlerts:        {Upserted: int64(len(write.Alerts))},
			pgsupply.TableSecurityScanningAlertCoverage: {Upserted: int64(len(write.Coverage))},
		},
	}, nil
}

func (s *fencedScanningStore) PurgeRetiredScopeScanningAlerts(_ context.Context, scopeID, generationID, retirementHint string) (pgsupply.WriteResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeGen[scopeID] != generationID || s.freshnessByGen[generationID] != retirementHint {
		return pgsupply.WriteResult{Superseded: true}, nil
	}
	deletedAlerts := int64(len(s.alertsByScope[scopeID]))
	deletedCoverage := int64(len(s.coverageByScope[scopeID]))
	delete(s.alertsByScope, scopeID)
	delete(s.coverageByScope, scopeID)
	return pgsupply.WriteResult{
		Tables: map[string]pgsupply.TableResult{
			pgsupply.TableSecurityScanningAlerts:        {Deleted: deletedAlerts},
			pgsupply.TableSecurityScanningAlertCoverage: {Deleted: deletedCoverage},
		},
	}, nil
}

// TestSecurityAlertRetirementProducerToConsumerReplayConvergence proves
// end-to-end producer -> projector -> reducer -> fenced read-model convergence
// and quiescence across seed, retire, duplicate replay, re-add, stale
// retirement replay, and concurrent -race contention.
func TestSecurityAlertRetirementProducerToConsumerReplayConvergence(t *testing.T) {
	t.Parallel()

	const scopeID = "security-alert:github:acme/retire-replay"
	observed := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	scopeVal := scope.IngestionScope{
		ScopeID:       scopeID,
		CollectorKind: scope.CollectorSecurityAlert,
	}
	store := newFencedScanningStore()
	loader := &replayAlertLoader{}
	handler := reducersecurityalert.SecurityAlertReconciliationHandler{
		FactLoader: loader,
		Writer:     noopReconciliationWriter{},
		ExtractManifestConsumptions: func([]reducersecurityalert.ProviderSecurityAlert, []facts.Envelope) []reducersecurityalert.SecurityAlertConsumption {
			return nil
		},
		ScanningAlertProjector: supplyreadmodel.NewProjector(store, nil),
	}
	makeAlert := func(genID, alertID string) []facts.Envelope {
		return []facts.Envelope{
			{
				FactID: "fact-" + alertID, ScopeID: scopeID, GenerationID: genID,
				FactKind: facts.SecurityAlertCodeScanningAlertFactKind, FencingToken: 1, ObservedAt: observed,
				Payload: map[string]any{
					"repository_id": "repository:r_retire1", "provider": "github_code_scanning",
					"provider_alert_id": alertID, "rule_id": "go/sql-injection",
				},
			},
			{
				FactID: "fact-cov-" + genID, ScopeID: scopeID, GenerationID: genID,
				FactKind: facts.SecurityAlertScanningCoverageFactKind, FencingToken: 1, ObservedAt: observed,
				Payload: map[string]any{
					"alert_kind": "code_scanning", "provider": "github_code_scanning",
					"collection_coverage_state": "complete", "collection_truncated": false,
				},
			},
		}
	}
	toReducerIntent := func(id string, in projectorintent.ReducerIntent) reducercontract.Intent {
		return reducercontract.Intent{
			IntentID: id, ScopeID: in.ScopeID, GenerationID: in.GenerationID,
			Domain: in.Domain, AttemptCount: 1, Payload: in.Payload,
		}
	}

	// 1. Seed gen-1 alerts + coverage via projector -> reducer.
	gen1 := scope.ScopeGeneration{GenerationID: "gen-1", ScopeID: scopeID, Status: scope.GenerationStatusActive, FreshnessHint: "active"}
	store.activateGeneration(scopeID, gen1.GenerationID, gen1.FreshnessHint)
	envs1 := makeAlert(gen1.GenerationID, "alert-1")
	loader.setFacts(envs1)
	intents1 := projectorsecurity.BuildSecurityAlertReconciliationReducerIntents(scopeVal, gen1, projectorintent.NewFactLookup(envs1))
	if len(intents1) != 1 {
		t.Fatalf("seed intents = %d, want 1", len(intents1))
	}
	if _, err := handler.Handle(t.Context(), toReducerIntent("intent-seed-1", intents1[0])); err != nil {
		t.Fatalf("seed Handle() error = %v", err)
	}
	if a, c := store.counts(scopeID); a != 1 || c != 1 {
		t.Fatalf("after seed counts = (alerts=%d, coverage=%d), want (1, 1)", a, c)
	}

	// 2. Retire scope with empty TrustedDeletion generation carrying RetirementFreshnessHint.
	genRetire := scope.ScopeGeneration{
		GenerationID: "gen-retire-1", ScopeID: scopeID,
		Status: scope.GenerationStatusActive, FreshnessHint: shard.RetirementFreshnessHint,
	}
	store.activateGeneration(scopeID, genRetire.GenerationID, genRetire.FreshnessHint)
	loader.setFacts(nil)
	retireIntents := projectorsecurity.BuildSecurityAlertReconciliationReducerIntents(scopeVal, genRetire, projectorintent.NewFactLookup(nil))
	if len(retireIntents) != 1 || !reducercontract.IsScopeRetirement(retireIntents[0].Payload) {
		t.Fatalf("retire intents = %+v, want 1 scope_retirement intent", retireIntents)
	}
	if _, err := handler.Handle(t.Context(), toReducerIntent("intent-retire-1", retireIntents[0])); err != nil {
		t.Fatalf("retire Handle() error = %v", err)
	}
	if a, c := store.counts(scopeID); a != 0 || c != 0 {
		t.Fatalf("after retire counts = (alerts=%d, coverage=%d), want (0, 0)", a, c)
	}

	// 3. Duplicate / replay retirement intent quiesces with zero deletes and zero rows.
	for i := range 2 {
		res, err := handler.Handle(t.Context(), toReducerIntent("intent-retire-replay", retireIntents[0]))
		if err != nil || res.Status != reducercontract.ResultStatusSucceeded {
			t.Fatalf("duplicate retire replay %d = (%+v, %v), want succeeded", i, res, err)
		}
		if a, c := store.counts(scopeID); a != 0 || c != 0 {
			t.Fatalf("after replay %d counts = (%d, %d), want (0, 0)", i, a, c)
		}
	}

	// 4. Re-add target on gen-2, then replay stale gen-retire-1 intent: fence preserves gen-2.
	gen2 := scope.ScopeGeneration{GenerationID: "gen-2", ScopeID: scopeID, Status: scope.GenerationStatusActive, FreshnessHint: "active"}
	store.activateGeneration(scopeID, gen2.GenerationID, gen2.FreshnessHint)
	envs2 := makeAlert(gen2.GenerationID, "alert-2")
	loader.setFacts(envs2)
	intents2 := projectorsecurity.BuildSecurityAlertReconciliationReducerIntents(scopeVal, gen2, projectorintent.NewFactLookup(envs2))
	if len(intents2) != 1 {
		t.Fatalf("re-add intents = %d, want 1", len(intents2))
	}
	if _, err := handler.Handle(t.Context(), toReducerIntent("intent-readd-2", intents2[0])); err != nil {
		t.Fatalf("re-add Handle() error = %v", err)
	}
	if a, c := store.counts(scopeID); a != 1 || c != 1 {
		t.Fatalf("after re-add counts = (%d, %d), want (1, 1)", a, c)
	}
	if _, err := handler.Handle(t.Context(), toReducerIntent("intent-stale-retire", retireIntents[0])); err != nil {
		t.Fatalf("stale retire replay Handle() error = %v", err)
	}
	if a, c := store.counts(scopeID); a != 1 || c != 1 {
		t.Fatalf("after stale retire replay counts = (%d, %d), want (1, 1) preserved", a, c)
	}

	// 5. Concurrent -race contention: race stale retirement replays against gen-2 re-upserts.
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for range 8 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if _, err := handler.Handle(t.Context(), toReducerIntent("intent-race-retire", retireIntents[0])); err != nil {
				errs <- err
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := handler.Handle(t.Context(), toReducerIntent("intent-race-upsert", intents2[0])); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent contention error = %v", err)
	}
	if a, c := store.counts(scopeID); a != 1 || c != 1 {
		t.Fatalf("after concurrent contention counts = (%d, %d), want (1, 1) converged", a, c)
	}
}
