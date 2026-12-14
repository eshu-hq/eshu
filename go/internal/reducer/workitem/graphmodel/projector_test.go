// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
	pgworkitem "github.com/eshu-hq/eshu/go/internal/storage/postgres/workitem/readmodel"
)

type fakeRows struct {
	current      []pgworkitem.CurrentItem
	byLink       []pgworkitem.CurrentItem
	gotKeys      []pgworkitem.Key
	gotFPs       []string
	currentCalls int
}

func (f *fakeRows) ListCurrent(_ context.Context, _ string, keys []pgworkitem.Key) ([]pgworkitem.CurrentItem, error) {
	f.currentCalls++
	f.gotKeys = keys
	return f.current, nil
}

func (f *fakeRows) ListByLinkFingerprints(_ context.Context, fps []string) ([]pgworkitem.CurrentItem, error) {
	f.gotFPs = fps
	return f.byLink, nil
}

type fakeIncidents struct {
	urls  []IncidentURL
	calls int
}

func (f *fakeIncidents) ListActiveIncidentURLs(context.Context) ([]IncidentURL, error) {
	f.calls++
	return f.urls, nil
}

type fakeWriter struct {
	graphs   []Write
	tracking [][]TrackingRow
	claims   []string
	writes   []string
	err      error
}

func (f *fakeWriter) WriteWorkItemGraph(_ context.Context, w Write) (WriteStats, error) {
	f.graphs = append(f.graphs, w)
	return WriteStats{NodesCreated: len(w.Nodes)}, f.err
}

func (f *fakeWriter) ClaimIncidentTracking(_ context.Context, rows []TrackingRow, claim string) (ClaimResult, error) {
	f.claims = append(f.claims, claim)
	return ClaimResult{}, nil
}

func (f *fakeWriter) WriteIncidentTracking(_ context.Context, rows []TrackingRow, claim string) (WriteStats, error) {
	f.tracking = append(f.tracking, rows)
	f.writes = append(f.writes, claim)
	return WriteStats{}, nil
}

func (f *fakeWriter) ReleaseIncidentTracking(_ context.Context, _ []TrackingRow, _ string) error {
	return nil
}

const incidentURL = "https://acme.pagerduty.com/incidents/P1"

func TestProjectWorkItemsProjectsStoredWinnersAndTracking(t *testing.T) {
	t.Parallel()
	winner := row("s", "1", "PROJ-1", func(w *pgworkitem.WorkItem) {
		w.ExternalLinks = []pgworkitem.ExternalLink{{URLFingerprint: IncidentFingerprint(incidentURL)}}
	})
	rows := &fakeRows{current: []pgworkitem.CurrentItem{winner}}
	incidents := &fakeIncidents{urls: []IncidentURL{{ProviderIncidentID: "P1", URL: incidentURL}}}
	writer := &fakeWriter{}
	p := &Projector{Rows: rows, Incidents: incidents, Writer: writer}

	// The write carries an older payload; the projector must use the stored winner.
	stale := winner.WorkItem
	stale.Summary = "stale"
	_, err := p.ProjectWorkItems(context.Background(), pgworkitem.Write{ScopeID: "s", GenerationID: "g1", Items: []pgworkitem.WorkItem{stale}})
	if err != nil {
		t.Fatalf("ProjectWorkItems() error = %v", err)
	}
	if len(writer.graphs) != 1 || writer.graphs[0].Nodes[0].Properties["summary"] != "Fix login" {
		t.Fatalf("graph writes = %+v, want the stored winner", writer.graphs)
	}
	if len(writer.tracking) != 1 || !slices.Equal(writer.tracking[0][0].IncidentUIDs, []string{IncidentUID("P1")}) {
		t.Fatalf("tracking writes = %+v, want TRACKED_BY from P1", writer.tracking)
	}
}

func TestProjectWorkItemsSkipsIncidentReadWithoutLinkFingerprints(t *testing.T) {
	t.Parallel()
	rows := &fakeRows{current: []pgworkitem.CurrentItem{row("s", "1", "PROJ-1", nil)}}
	incidents := &fakeIncidents{}
	writer := &fakeWriter{}
	p := &Projector{Rows: rows, Incidents: incidents, Writer: writer}
	if _, err := p.ProjectWorkItems(context.Background(), pgworkitem.Write{ScopeID: "s", GenerationID: "g1"}); err != nil {
		t.Fatalf("ProjectWorkItems() error = %v", err)
	}
	if incidents.calls != 0 {
		t.Fatalf("incident reads = %d, want 0 when no link carries a fingerprint", incidents.calls)
	}
	// An empty tracking set still reaches the writer so stale TRACKED_BY retracts.
	if len(writer.tracking) != 1 || len(writer.tracking[0][0].IncidentUIDs) != 0 {
		t.Fatalf("tracking writes = %+v, want one empty row", writer.tracking)
	}
}

func TestProjectWorkItemsWrapsWriterErrors(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("neo4j down")
	p := &Projector{
		Rows:      &fakeRows{current: []pgworkitem.CurrentItem{row("s", "1", "PROJ-1", nil)}},
		Incidents: &fakeIncidents{},
		Writer:    &fakeWriter{err: sentinel},
	}
	_, err := p.ProjectWorkItems(context.Background(), pgworkitem.Write{ScopeID: "s", GenerationID: "g1"})
	if !errors.Is(err, sentinel) {
		t.Fatalf("error = %v, want wrapped %v", err, sentinel)
	}
}

func TestReconcileIncidentTrackingRebuildsItemsNamingTheIncident(t *testing.T) {
	t.Parallel()
	item := row("jira-scope", "1", "PROJ-1", func(w *pgworkitem.WorkItem) {
		w.ExternalLinks = []pgworkitem.ExternalLink{{URLFingerprint: IncidentFingerprint(incidentURL)}}
	})
	rows := &fakeRows{byLink: []pgworkitem.CurrentItem{item}}
	incidents := &fakeIncidents{urls: []IncidentURL{
		{ProviderIncidentID: "P1", URL: incidentURL},
		{ProviderIncidentID: "P9", URL: incidentURL + "#same-page"},
	}}
	writer := &fakeWriter{}
	p := &Projector{Rows: rows, Incidents: incidents, Writer: writer}
	records := []facts.Envelope{
		{FactKind: factsincident.IncidentRecordFactKind, SchemaVersion: "1.0.0", Payload: map[string]any{
			"provider": "pagerduty", "provider_incident_id": "P1", "source_url": incidentURL,
		}},
		{FactKind: factsincident.IncidentRecordFactKind, SchemaVersion: "1.0.0", Payload: map[string]any{"provider": "pagerduty"}},
		{FactKind: factsincident.IncidentAlertFactKind, SchemaVersion: "1.0.0", Payload: map[string]any{"provider": "pagerduty"}},
	}
	if err := p.ReconcileIncidentTracking(context.Background(), "pd:acme", "gen-1", records); err != nil {
		t.Fatalf("ReconcileIncidentTracking() error = %v", err)
	}
	if !slices.Equal(rows.gotFPs, []string{IncidentFingerprint(incidentURL)}) {
		t.Fatalf("fingerprints = %v", rows.gotFPs)
	}
	if len(writer.tracking) != 1 {
		t.Fatalf("tracking writes = %d, want 1", len(writer.tracking))
	}
	got := writer.tracking[0][0]
	if got.UID != NodeUID("jira-scope", "jira", "1") || len(got.IncidentUIDs) != 0 {
		t.Fatalf("tracking row = %+v, want the item under its own scope with no edge (two incidents share the url)", got)
	}
}

func TestProjectorRejectsMissingDependencies(t *testing.T) {
	t.Parallel()
	var p *Projector
	if _, err := p.ProjectWorkItems(context.Background(), pgworkitem.Write{}); !errors.Is(err, errProjectorIncomplete) {
		t.Fatalf("nil projector error = %v", err)
	}
	if err := (&Projector{}).ReconcileIncidentTracking(context.Background(), "s", "g", nil); !errors.Is(err, errProjectorIncomplete) {
		t.Fatalf("empty projector error = %v", err)
	}
}
