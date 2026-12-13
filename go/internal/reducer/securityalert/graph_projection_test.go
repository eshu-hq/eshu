// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/graphmodel"
)

type recordingAlertGraphProjector struct {
	inputs []graphmodel.SecurityAlertInput
	err    error
}

func (p *recordingAlertGraphProjector) ProjectSecurityAlerts(_ context.Context, in graphmodel.SecurityAlertInput) (graphmodel.WriteStats, error) {
	p.inputs = append(p.inputs, in)
	return graphmodel.WriteStats{}, p.err
}

// TestSecurityAlertReconciliationProjectsAlertGraph proves the handler loads
// all three alert kinds and projects them into the graph once per
// generation, never on a later partition, and fails the intent on a graph
// error.
func TestSecurityAlertReconciliationProjectsAlertGraph(t *testing.T) {
	t.Parallel()

	const scopeID, genID = "security-alert://github/example-org", "gen-1"
	dep := facts.Envelope{
		FactID: "dep-1", ScopeID: scopeID, GenerationID: genID, FactKind: facts.SecurityAlertRepositoryAlertFactKind,
		Payload: map[string]any{"repository_id": "repository:r1"},
	}
	code := facts.Envelope{
		FactID: "code-1", ScopeID: scopeID, GenerationID: genID, FactKind: facts.SecurityAlertCodeScanningAlertFactKind,
		Payload: map[string]any{"repository_id": "repository:r1", "rule_id": "js/xss"},
	}
	other := facts.Envelope{FactID: "other", ScopeID: scopeID, GenerationID: genID, FactKind: "unrelated.kind"}
	noop := func([]ProviderSecurityAlert, []facts.Envelope) []SecurityAlertConsumption { return nil }
	intent := func(payload map[string]any) reducercontract.Intent {
		return reducercontract.Intent{
			IntentID: "intent-graph", ScopeID: scopeID, GenerationID: genID,
			Domain: reducercontract.DomainSecurityAlertReconciliation, AttemptCount: 1, Payload: payload,
		}
	}
	for _, tc := range []struct {
		name    string
		payload map[string]any
		want    int
	}{
		{"unpartitioned", nil, 1},
		{"later partition", map[string]any{"partition_index": 1, "partition_count": 2, "partition_repository_ids": []any{"repository:r2"}, "include_unscoped_alerts": false}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			projector := &recordingAlertGraphProjector{}
			handler := SecurityAlertReconciliationHandler{
				FactLoader:                  &kindFilteringAlertLoader{scopeFacts: []facts.Envelope{dep, code, other}},
				Writer:                      &recordingSecurityAlertReconciliationWriter{},
				ExtractManifestConsumptions: noop,
				GraphProjector:              projector,
			}
			if _, err := handler.Handle(context.Background(), intent(tc.payload)); err != nil {
				t.Fatalf("Handle: %v", err)
			}
			if len(projector.inputs) != tc.want {
				t.Fatalf("graph calls = %d, want %d", len(projector.inputs), tc.want)
			}
			if tc.want == 1 && len(projector.inputs[0].Envelopes) != 2 {
				t.Fatalf("graph envelopes = %d, want the two alert facts", len(projector.inputs[0].Envelopes))
			}
		})
	}

	sentinel := errors.New("neo4j down")
	handler := SecurityAlertReconciliationHandler{
		FactLoader: &kindFilteringAlertLoader{scopeFacts: []facts.Envelope{dep}}, Writer: &recordingSecurityAlertReconciliationWriter{},
		ExtractManifestConsumptions: noop, GraphProjector: &recordingAlertGraphProjector{err: sentinel},
	}
	if _, err := handler.Handle(context.Background(), intent(nil)); !errors.Is(err, sentinel) {
		t.Fatalf("Handle error = %v, want the graph error wrapped", err)
	}
}
