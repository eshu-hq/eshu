// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incidentstore

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/workitem/graphmodel"
)

func TestListActiveIncidentURLsReadsActiveRecordURLs(t *testing.T) {
	t.Parallel()
	loader := PostgresActiveIncidentURLLoader{DB: stubAppliedRoutingQueryer{rows: [][]any{
		{" P1 ", "https://acme.pagerduty.com/incidents/P1"},
		{nil, "https://acme.pagerduty.com/incidents/P2"},
		{"P3", nil},
	}}}
	got, err := loader.ListActiveIncidentURLs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := graphmodel.IncidentURL{ProviderIncidentID: "P1", URL: "https://acme.pagerduty.com/incidents/P1"}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("ListActiveIncidentURLs = %+v, want [%+v] (rows without an id or url are dropped)", got, want)
	}
}

func TestListActiveIncidentURLsQueryReadsOnlyActiveLiveRecords(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"fact.fact_kind = 'incident.record'",
		"fact.is_tombstone = FALSE",
		"scope.active_generation_id = fact.generation_id",
		"generation.status = 'active'",
		"COALESCE(NULLIF(fact.payload->>'sanitized_html_url', ''), fact.payload->>'source_url')",
	} {
		if !strings.Contains(ListActiveIncidentURLsQuery, want) {
			t.Errorf("query lacks %q", want)
		}
	}
}

func TestListActiveIncidentURLsWrapsQueryErrors(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("pg down")
	if _, err := (PostgresActiveIncidentURLLoader{DB: stubAppliedRoutingQueryer{err: sentinel}}).ListActiveIncidentURLs(context.Background()); !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want wrapped sentinel", err)
	}
	if _, err := (PostgresActiveIncidentURLLoader{}).ListActiveIncidentURLs(context.Background()); err == nil {
		t.Fatal("a nil database must fail")
	}
}
