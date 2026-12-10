// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema"

	"github.com/eshu-hq/eshu/go/internal/facts"
	incidentfacts "github.com/eshu-hq/eshu/go/internal/facts/incident"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	incidentreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/incident/readmodel"
)

type recordingIncidentReadModelProjector struct {
	reqs   []incidentreadmodel.Request
	result incidentreadmodel.Result
	err    error
}

func (r *recordingIncidentReadModelProjector) Project(_ context.Context, req incidentreadmodel.Request) (incidentreadmodel.Result, error) {
	r.reqs = append(r.reqs, req)
	return r.result, r.err
}

type staticIncidentRoutingLoader struct {
	raw IncidentRoutingRawEvidence
}

func (l staticIncidentRoutingLoader) LoadIncidentRoutingRawEvidence(_ context.Context, _ string, _ string) (IncidentRoutingRawEvidence, error) {
	return l.raw, nil
}

type noopIncidentRoutingWriter struct{}

func (noopIncidentRoutingWriter) RetractIncidentRoutingEvidence(_ context.Context, _ []string, _ string, _ string) error {
	return nil
}

func (noopIncidentRoutingWriter) WriteIncidentRoutingEvidence(_ context.Context, _ []map[string]any, _ string, _ string, _ string) error {
	return nil
}

func TestIncidentRoutingMaterializationHandlerInvokesReadModelProjector(t *testing.T) {
	t.Parallel()

	env := facts.Envelope{
		FactID:        "f-alert-1",
		FactKind:      incidentfacts.IncidentAlertFactKind,
		SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"provider":             "pagerduty",
			"provider_incident_id": "PINC1",
			"provider_alert_id":    "PAL1",
		},
	}
	proj := &recordingIncidentReadModelProjector{result: incidentreadmodel.Result{IncidentsBuilt: 1}}
	handler := IncidentRoutingMaterializationHandler{
		Loader:             staticIncidentRoutingLoader{raw: IncidentRoutingRawEvidence{Facts: []facts.Envelope{env}}},
		Writer:             noopIncidentRoutingWriter{},
		ReadModelProjector: proj,
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "int-1",
		Domain:       reducercontract.DomainIncidentRoutingMaterialization,
		ScopeID:      "pd:acme",
		GenerationID: "gen-1",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(proj.reqs) != 1 {
		t.Fatalf("ReadModelProjector calls = %d, want 1", len(proj.reqs))
	}
	if proj.reqs[0].ScopeID != "pd:acme" || proj.reqs[0].GenerationID != "gen-1" || !proj.reqs[0].ReconcileComplete {
		t.Fatalf("unexpected request = %+v", proj.reqs[0])
	}
	if len(proj.reqs[0].Envelopes) != 1 || proj.reqs[0].Envelopes[0].FactID != "f-alert-1" {
		t.Fatalf("envelopes = %+v, want [f-alert-1]", proj.reqs[0].Envelopes)
	}
}

// TestIncidentRoutingMaterializationHandlerDeltaGenerationNotComplete proves
// a git delta generation projects the incident read models with
// ReconcileComplete=false so rows from unchanged files are never pruned.
func TestIncidentRoutingMaterializationHandlerDeltaGenerationNotComplete(t *testing.T) {
	t.Parallel()

	repo := facts.Envelope{
		FactID:        "f-repo-1",
		FactKind:      factload.FactKindRepository,
		SchemaVersion: "1.0.0",
		Payload:       map[string]any{"repo_id": "repo-1", "delta_generation": true},
	}
	proj := &recordingIncidentReadModelProjector{}
	handler := IncidentRoutingMaterializationHandler{
		Loader:             staticIncidentRoutingLoader{raw: IncidentRoutingRawEvidence{Facts: []facts.Envelope{repo}}},
		Writer:             noopIncidentRoutingWriter{},
		ReadModelProjector: proj,
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "int-delta",
		Domain:       reducercontract.DomainIncidentRoutingMaterialization,
		ScopeID:      "pd:acme",
		GenerationID: "gen-delta",
	}); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(proj.reqs) != 1 {
		t.Fatalf("ReadModelProjector calls = %d, want 1", len(proj.reqs))
	}
	if proj.reqs[0].ReconcileComplete {
		t.Fatal("ReconcileComplete = true on a delta generation, want false")
	}
}

// TestIncidentRoutingMaterializationHandlerCountsSharedQuarantineOnce proves a
// malformed fact quarantined by both the routing-evidence decode and the
// read-model projector (both decode the same envelopes) is counted once in
// the handler's input_invalid signal.
func TestIncidentRoutingMaterializationHandlerCountsSharedQuarantineOnce(t *testing.T) {
	t.Parallel()

	bad := facts.Envelope{
		FactID:        "f-bad-inc",
		FactKind:      incidentfacts.IncidentRecordFactKind,
		SchemaVersion: "1.0.0",
		Payload:       map[string]any{"provider": "pagerduty"}, // missing provider_incident_id
	}
	proj := &recordingIncidentReadModelProjector{result: incidentreadmodel.Result{
		Quarantined: []factdecode.QuarantinedFact{{
			FactID:         "f-bad-inc",
			FactKind:       incidentfacts.IncidentRecordFactKind,
			Field:          "provider_incident_id",
			Classification: factschema.ClassificationInputInvalid,
		}},
	}}
	handler := IncidentRoutingMaterializationHandler{
		Loader:             staticIncidentRoutingLoader{raw: IncidentRoutingRawEvidence{Facts: []facts.Envelope{bad}}},
		Writer:             noopIncidentRoutingWriter{},
		ReadModelProjector: proj,
	}

	res, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "int-dedupe",
		Domain:       reducercontract.DomainIncidentRoutingMaterialization,
		ScopeID:      "pd:acme",
		GenerationID: "gen-1",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if got := res.SubSignals["input_invalid_facts"]; got != 1 {
		t.Fatalf("input_invalid_facts = %v, want 1 (shared fact counted once)", got)
	}
}

func TestIncidentRoutingMaterializationHandlerPropagatesReadModelProjectorError(t *testing.T) {
	t.Parallel()

	wantErr := errors.New("pagerduty store failed")
	handler := IncidentRoutingMaterializationHandler{
		Loader:             staticIncidentRoutingLoader{},
		Writer:             noopIncidentRoutingWriter{},
		ReadModelProjector: &recordingIncidentReadModelProjector{err: wantErr},
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "int-2",
		Domain:       reducercontract.DomainIncidentRoutingMaterialization,
		ScopeID:      "pd:acme",
		GenerationID: "gen-2",
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("Handle() error = %v, want wrapped %v", err, wantErr)
	}
}

// ProbeScope satisfies IncidentReadModelProjector; it reports prior rows on
// the active generation so a zero-refresh intent takes the prune path in
// these tests.
func (r *recordingIncidentReadModelProjector) ProbeScope(context.Context, string, string) (incidentreadmodel.ScopeProbe, error) {
	return incidentreadmodel.ScopeProbe{HasRows: true}, nil
}
