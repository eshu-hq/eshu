// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workitem

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	pgworkitem "github.com/eshu-hq/eshu/go/internal/storage/postgres/workitem/readmodel"
)

var observed = time.Date(2026, 12, 14, 2, 0, 0, 0, time.UTC)

type stubLoader struct{ envelopes []facts.Envelope }

func (s stubLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return s.envelopes, nil
}

type recordingWriter struct {
	writes []pgworkitem.Write
	result pgworkitem.Result
	err    error
}

func (r *recordingWriter) Upsert(_ context.Context, w pgworkitem.Write) (pgworkitem.Result, error) {
	r.writes = append(r.writes, w)
	return r.result, r.err
}

func envelope(kind, id, gen string, token int64, payload map[string]any) facts.Envelope {
	return facts.Envelope{
		FactID: id, ScopeID: "jira:site", GenerationID: gen, FactKind: kind, SchemaVersion: "1.0.0",
		FencingToken: token, ObservedAt: observed, Payload: payload,
	}
}

func record(id, key string) map[string]any {
	return map[string]any{
		"provider": "jira", "provider_work_item_id": id, "work_item_key": key,
		"summary": "Fix login", "project_key": "PROJ", "status_name": "In Progress",
		"issue_type_name": "Bug", "priority": "High", "labels": []any{"b", "a", "a"},
		"updated_at":  "2026-12-13T10:00:00Z",
		"issue_links": []any{map[string]any{"link_type": "blocks", "direction": "outward", "target_work_item_key": "PROJ-9"}},
	}
}

func intent() reducercontract.Intent {
	return reducercontract.Intent{IntentID: "i1", ScopeID: "jira:site", GenerationID: "gen-2", Domain: reducercontract.DomainWorkItemReadModel}
}

func TestHandleProjectsRecordsWithTheirExternalLinks(t *testing.T) {
	t.Parallel()
	writer := &recordingWriter{result: pgworkitem.Result{Upserted: 2}}
	loader := stubLoader{envelopes: []facts.Envelope{
		envelope(facts.WorkItemRecordFactKind, "f1", "gen-2", 3, record("10001", "PROJ-1")),
		envelope(facts.WorkItemRecordFactKind, "f2", "gen-2", 3, record("10002", "PROJ-2")),
		envelope(facts.WorkItemExternalLinkFactKind, "l1", "gen-2", 3, map[string]any{
			"provider": "jira", "provider_work_item_id": "10001", "linked_repository_id": "repo-b", "sanitized_url": "https://git/b",
		}),
		envelope(facts.WorkItemExternalLinkFactKind, "l2", "gen-2", 3, map[string]any{
			"provider": "jira", "work_item_key": "PROJ-1", "linked_repository_id": "repo-a",
		}),
		envelope(facts.WorkItemExternalLinkFactKind, "l3", "gen-2", 3, map[string]any{
			"provider": "jira", "provider_work_item_id": "99999", "linked_repository_id": "repo-x",
		}),
		// Another generation's record is not this write's.
		envelope(facts.WorkItemRecordFactKind, "f0", "gen-1", 9, record("10003", "PROJ-3")),
	}}
	res, err := Handler{FactLoader: loader, Writer: writer}.Handle(context.Background(), intent())
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if res.Status != reducercontract.ResultStatusSucceeded || res.CanonicalWrites != 2 {
		t.Fatalf("result = %+v", res)
	}
	if len(writer.writes) != 1 {
		t.Fatalf("writes = %d", len(writer.writes))
	}
	w := writer.writes[0]
	if w.ScopeID != "jira:site" || w.GenerationID != "gen-2" || len(w.Items) != 2 {
		t.Fatalf("write = %+v", w)
	}
	first := w.Items[0]
	if first.ProviderWorkItemID != "10001" || first.WorkItemKey != "PROJ-1" || first.Status != "In Progress" || first.IssueType != "Bug" {
		t.Fatalf("first item = %+v", first)
	}
	if first.GenerationID != "gen-2" || first.Token != 3 || !first.ObservedAt.Equal(observed) {
		t.Fatalf("fence = %+v", first.Fence)
	}
	if got := first.LinkedRepositoryIDs; len(got) != 2 || got[0] != "repo-a" || got[1] != "repo-b" {
		t.Fatalf("linked repos = %v, want links by id and by key merged", got)
	}
	if len(first.ExternalLinks) != 2 || len(w.Items[1].ExternalLinks) != 0 {
		t.Fatalf("external links = %+v / %+v", first.ExternalLinks, w.Items[1].ExternalLinks)
	}
	if got := first.Labels; len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("labels = %v", got)
	}
	if first.UpdatedAt == nil || !first.UpdatedAt.Equal(time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("updated_at = %v", first.UpdatedAt)
	}
	if len(first.IssueLinks) != 1 || first.IssueLinks[0].TargetWorkItemKey != "PROJ-9" {
		t.Fatalf("issue links = %+v", first.IssueLinks)
	}
}

func TestHandleTombstoneBecomesDeletion(t *testing.T) {
	t.Parallel()
	writer := &recordingWriter{}
	tomb := envelope(facts.WorkItemRecordFactKind, "f1", "gen-2", 4, record("10001", "PROJ-1"))
	tomb.IsTombstone = true
	if _, err := (Handler{FactLoader: stubLoader{envelopes: []facts.Envelope{tomb}}, Writer: writer}).Handle(context.Background(), intent()); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	w := writer.writes[0]
	if len(w.Items) != 0 || len(w.Deletions) != 1 || w.Deletions[0].ProviderWorkItemID != "10001" || w.Deletions[0].Token != 4 {
		t.Fatalf("write = %+v", w)
	}
}

func TestHandleQuarantinesMalformedFactsAndKeepsTheRest(t *testing.T) {
	t.Parallel()
	writer := &recordingWriter{}
	bad := record("10002", "PROJ-2")
	bad["created_at"] = "13/12/2026"
	missing := record("10003", "PROJ-3")
	delete(missing, "work_item_key")
	loader := stubLoader{envelopes: []facts.Envelope{
		envelope(facts.WorkItemRecordFactKind, "f1", "gen-2", 1, record("10001", "PROJ-1")),
		envelope(facts.WorkItemRecordFactKind, "f2", "gen-2", 1, bad),
		envelope(facts.WorkItemRecordFactKind, "f3", "gen-2", 1, missing),
	}}
	res, err := Handler{FactLoader: loader, Writer: writer}.Handle(context.Background(), intent())
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(writer.writes[0].Items) != 1 {
		t.Fatalf("items = %d, want only the valid record", len(writer.writes[0].Items))
	}
	if res.SubSignals["input_invalid_facts"] != 2 {
		t.Fatalf("sub signals = %v, want 2 input_invalid", res.SubSignals)
	}
}

func TestHandleFailsOnWriterError(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	_, err := Handler{FactLoader: stubLoader{}, Writer: &recordingWriter{err: boom}}.Handle(context.Background(), intent())
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want wrapped writer error", err)
	}
}

func TestHandleRejectsWrongDomainAndMissingDependencies(t *testing.T) {
	t.Parallel()
	wrong := intent()
	wrong.Domain = reducercontract.DomainSecretsIAMTrustChain
	if _, err := (Handler{FactLoader: stubLoader{}, Writer: &recordingWriter{}}).Handle(context.Background(), wrong); err == nil {
		t.Fatal("accepted another domain")
	}
	if _, err := (Handler{Writer: &recordingWriter{}}).Handle(context.Background(), intent()); !errors.Is(err, errFactLoaderRequired) {
		t.Fatalf("err = %v", err)
	}
	if _, err := (Handler{FactLoader: stubLoader{}}).Handle(context.Background(), intent()); !errors.Is(err, errWriterRequired) {
		t.Fatalf("err = %v", err)
	}
}

func TestDomainDefinitionValidates(t *testing.T) {
	t.Parallel()
	def := DomainDefinition()
	def.Handler = Handler{}
	if err := def.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}
