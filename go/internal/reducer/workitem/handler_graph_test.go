// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workitem

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/workitem/graphmodel"
	pgworkitem "github.com/eshu-hq/eshu/go/internal/storage/postgres/workitem/readmodel"
)

type recordingGraphProjector struct {
	writes []pgworkitem.Write
	err    error
}

func (r *recordingGraphProjector) ProjectWorkItems(_ context.Context, w pgworkitem.Write) (graphmodel.WriteStats, error) {
	r.writes = append(r.writes, w)
	return graphmodel.WriteStats{}, r.err
}

func linkLoader() stubLoader {
	return stubLoader{envelopes: []facts.Envelope{
		envelope(facts.WorkItemRecordFactKind, "f1", "gen-2", 3, record("10001", "PROJ-1")),
		envelope(facts.WorkItemExternalLinkFactKind, "l1", "gen-2", 3, map[string]any{
			"provider": "jira", "provider_work_item_id": "10001",
			"sanitized_url": "https://acme.pagerduty.com/incidents/P1",
		}),
		envelope(facts.WorkItemExternalLinkFactKind, "l2", "gen-2", 3, map[string]any{
			"provider": "jira", "provider_work_item_id": "10001", "url_fingerprint": "sha256:not-hex",
		}),
	}}
}

func TestHandleStampsTheSanitizedURLFingerprintOnExternalLinks(t *testing.T) {
	t.Parallel()
	writer := &recordingWriter{result: pgworkitem.Result{Upserted: 1}}
	if _, err := (Handler{FactLoader: linkLoader(), Writer: writer}).Handle(context.Background(), intent()); err != nil {
		t.Fatal(err)
	}
	links := writer.writes[0].Items[0].ExternalLinks
	want := map[string]bool{graphmodel.IncidentFingerprint("https://acme.pagerduty.com/incidents/P1"): false, "": false}
	for _, link := range links {
		if _, ok := want[link.URLFingerprint]; !ok {
			t.Fatalf("link fingerprint %q is neither the sanitized URL's nor blank (a malformed reported value is dropped)", link.URLFingerprint)
		}
		want[link.URLFingerprint] = true
	}
	for fp, seen := range want {
		if !seen {
			t.Fatalf("no link carried fingerprint %q: %+v", fp, links)
		}
	}
}

func TestHandleProjectsTheGraphAfterACommittedWrite(t *testing.T) {
	t.Parallel()
	writer := &recordingWriter{result: pgworkitem.Result{Upserted: 1}}
	graph := &recordingGraphProjector{}
	if _, err := (Handler{FactLoader: linkLoader(), Writer: writer, GraphProjector: graph}).Handle(context.Background(), intent()); err != nil {
		t.Fatal(err)
	}
	if len(graph.writes) != 1 || graph.writes[0].ScopeID != "jira:site" || len(graph.writes[0].Items) != 1 {
		t.Fatalf("graph projections = %+v, want the committed write", graph.writes)
	}
}

func TestHandleSkipsTheGraphForASupersededWrite(t *testing.T) {
	t.Parallel()
	writer := &recordingWriter{result: pgworkitem.Result{Superseded: true, StaleSkipped: 1}}
	graph := &recordingGraphProjector{}
	if _, err := (Handler{FactLoader: linkLoader(), Writer: writer, GraphProjector: graph}).Handle(context.Background(), intent()); err != nil {
		t.Fatal(err)
	}
	if len(graph.writes) != 0 {
		t.Fatalf("a superseded write projected the graph %d times, want 0", len(graph.writes))
	}
}

func TestHandleFailsTheIntentWhenTheGraphProjectionFails(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("neo4j unavailable")
	writer := &recordingWriter{result: pgworkitem.Result{Upserted: 1}}
	_, err := (Handler{FactLoader: linkLoader(), Writer: writer, GraphProjector: &recordingGraphProjector{err: sentinel}}).Handle(context.Background(), intent())
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want the wrapped graph error so the queue retries", err)
	}
}
