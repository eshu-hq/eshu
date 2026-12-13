// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/readmodel"
)

// kindFilteringAlertLoader returns only the requested kinds, as the Postgres
// fact store does.
type kindFilteringAlertLoader struct {
	scopeFacts      []facts.Envelope
	scanningLoadErr error
}

func (l *kindFilteringAlertLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return append([]facts.Envelope(nil), l.scopeFacts...), nil
}

func (l *kindFilteringAlertLoader) ListFactsByKind(_ context.Context, _, _ string, kinds []string) ([]facts.Envelope, error) {
	if l.scanningLoadErr != nil && slices.Contains(kinds, facts.SecurityAlertCodeScanningAlertFactKind) {
		return nil, l.scanningLoadErr
	}
	var out []facts.Envelope
	for _, env := range l.scopeFacts {
		if slices.Contains(kinds, env.FactKind) {
			out = append(out, env)
		}
	}
	return out, nil
}

type recordingScanningAlertProjector struct {
	requests []supplyreadmodel.ScanningAlertsRequest
	result   supplyreadmodel.Result
	err      error
}

func (p *recordingScanningAlertProjector) ProjectScanningAlerts(_ context.Context, req supplyreadmodel.ScanningAlertsRequest) (supplyreadmodel.Result, error) {
	p.requests = append(p.requests, req)
	return p.result, p.err
}

// TestSecurityAlertReconciliationProjectsScanningAlerts proves the handler
// loads the scanning alert kinds and projects them once per generation: on
// the unpartitioned intent and on partition 0, never on another partition.
func TestSecurityAlertReconciliationProjectsScanningAlerts(t *testing.T) {
	t.Parallel()

	const scopeID, genID = "security-alert://github/example-org", "gen-1"
	code := facts.Envelope{
		FactID: "code-1", ScopeID: scopeID, GenerationID: genID, FactKind: facts.SecurityAlertCodeScanningAlertFactKind,
		Payload: map[string]any{"repository_id": "repository:r1", "rule_id": "js/xss"},
	}
	secret := facts.Envelope{
		FactID: "secret-1", ScopeID: scopeID, GenerationID: genID, FactKind: facts.SecurityAlertSecretScanningAlertFactKind,
		Payload: map[string]any{"repository_id": "repository:r1", "secret_type": "example_token"},
	}
	noop := func([]ProviderSecurityAlert, []facts.Envelope) []SecurityAlertConsumption { return nil }
	intent := func(payload map[string]any) reducercontract.Intent {
		return reducercontract.Intent{
			IntentID: "intent-scan", ScopeID: scopeID, GenerationID: genID,
			Domain: reducercontract.DomainSecurityAlertReconciliation, AttemptCount: 1, Payload: payload,
		}
	}
	cases := []struct {
		name    string
		payload map[string]any
		want    int
	}{
		{"unpartitioned", nil, 1},
		{"partition zero", map[string]any{"partition_index": 0, "partition_count": 2, "partition_repository_ids": []any{"repository:r1"}, "include_unscoped_alerts": true}, 1},
		{"later partition", map[string]any{"partition_index": 1, "partition_count": 2, "partition_repository_ids": []any{"repository:r2"}, "include_unscoped_alerts": false}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			projector := &recordingScanningAlertProjector{result: supplyreadmodel.Result{Quarantined: []factdecode.QuarantinedFact{
				{FactID: "secret-bad", FactKind: facts.SecurityAlertSecretScanningAlertFactKind, Classification: "input_invalid"},
			}}}
			handler := SecurityAlertReconciliationHandler{
				FactLoader:                  &kindFilteringAlertLoader{scopeFacts: []facts.Envelope{code, secret}},
				Writer:                      &recordingSecurityAlertReconciliationWriter{},
				ExtractManifestConsumptions: noop,
				ScanningAlertProjector:      projector,
			}
			res, err := handler.Handle(context.Background(), intent(tc.payload))
			if err != nil {
				t.Fatalf("Handle: %v", err)
			}
			if len(projector.requests) != tc.want {
				t.Fatalf("projector calls = %d, want %d", len(projector.requests), tc.want)
			}
			if tc.want == 0 {
				return
			}
			if got := len(projector.requests[0].Envelopes); got != 2 {
				t.Fatalf("projected envelopes = %d, want the code and secret alerts", got)
			}
			if got := res.SubSignals["input_invalid_facts"]; got != 1 {
				t.Fatalf("input_invalid_facts = %v, want the projector's quarantine recorded", got)
			}
		})
	}

	loadSentinel := errors.New("scanning load unavailable")
	failingLoad := SecurityAlertReconciliationHandler{
		FactLoader:                  &kindFilteringAlertLoader{scopeFacts: []facts.Envelope{code}, scanningLoadErr: loadSentinel},
		Writer:                      &recordingSecurityAlertReconciliationWriter{},
		ExtractManifestConsumptions: noop,
		ScanningAlertProjector:      &recordingScanningAlertProjector{},
	}
	if _, err := failingLoad.Handle(context.Background(), intent(nil)); !errors.Is(err, loadSentinel) {
		t.Fatalf("Handle() error = %v, want %v wrapped when loading scanning alerts fails", err, loadSentinel)
	}

	projectSentinel := errors.New("store down")
	failing := SecurityAlertReconciliationHandler{
		FactLoader:                  &kindFilteringAlertLoader{scopeFacts: []facts.Envelope{code}},
		Writer:                      &recordingSecurityAlertReconciliationWriter{},
		ExtractManifestConsumptions: noop,
		ScanningAlertProjector:      &recordingScanningAlertProjector{err: projectSentinel},
	}
	if _, err := failing.Handle(context.Background(), intent(nil)); !errors.Is(err, projectSentinel) {
		t.Fatalf("Handle() error = %v, want %v wrapped when scanning alert projection fails", err, projectSentinel)
	}
}
