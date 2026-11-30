// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql/driver"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/incident/model"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// TestPostgresIncidentContextStoreScopedCallerWithoutScopeFailsOnDecodeDrop is
// the #11853 regression: two scopes hold the same incident id, the granted
// scope's row cannot be decoded, and the foreign scope's row can. A scoped
// caller that omits scope_id must not receive the foreign row — the decode
// disagreement resolves to not-found, never to foreign data. Unscoped callers
// are unchanged (see
// TestPostgresIncidentContextStoreReadsTheSoleWellFormedAnchor).
func TestPostgresIncidentContextStoreScopedCallerWithoutScopeFailsOnDecodeDrop(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	db, _ := openIncidentContextStoreTestDB(t, []incidentContextStoreQueryResult{
		{
			match:   "fact.fact_kind = 'incident.record'",
			columns: incidentContextFactColumns(),
			rows: [][]driver.Value{
				{
					"incident-fact-granted-unreadable",
					"pagerduty:account:granted",
					"generation-granted",
					"reported",
					"https://example.pagerduty.com/incidents/PABC123",
					"PABC123",
					observedAt,
					// A schema major this build does not support: the row is
					// stored and matches the incident identity, but the typed
					// decode seam drops it.
					"9.0.0",
					[]byte(`{"provider":"pagerduty","provider_incident_id":"PABC123","service":{"id":"PSVC-GRANTED"},"status":"triggered","title":"granted but unreadable"}`),
				},
				{
					"incident-fact-foreign",
					"pagerduty:account:foreign",
					"generation-foreign",
					"reported",
					"https://example.pagerduty.com/incidents/PABC123",
					"PABC123",
					observedAt,
					"1.0.0",
					[]byte(`{"provider":"pagerduty","provider_incident_id":"PABC123","status":"triggered","title":"foreign incident"}`),
				},
			},
		},
	})

	_, err := NewStore(db).ReadIncidentContext(
		scopedRuntimeContext([]string{"repo-team-a"}, nil),
		model.IncidentContextFilter{
			Provider:           "pagerduty",
			ProviderIncidentID: "PABC123",
			Limit:              10,
		},
	)
	if !errors.Is(err, model.ErrIncidentContextNotFound) {
		t.Fatalf("ReadIncidentContext() error = %T %v, want ErrIncidentContextNotFound", err, err)
	}
}

// TestAnchorDecodeDropFailsScopedRead pins the fail-closed helper: only a
// scoped caller that omitted scope_id fails on decoded drops. Every other
// combination keeps the usual selection outcome.
func TestAnchorDecodeDropFailsScopedRead(t *testing.T) {
	t.Parallel()

	scoped := querycontract.RepositoryAccessFilterFromContext(scopedRuntimeContext([]string{"repo-a"}, nil))
	emptyScoped := querycontract.RepositoryAccessFilterFromContext(scopedRuntimeContext(nil, nil))
	unscoped := querycontract.RepositoryAccessFilterFromContext(context.Background())

	for _, tc := range []struct {
		name       string
		access     querycontract.RepositoryAccessFilter
		scopeID    string
		matched    int
		wellFormed int
		want       bool
	}{
		{name: "scoped scope-less read with a drop fails", access: scoped, matched: 2, wellFormed: 1, want: true},
		{name: "unscoped read with a drop serves", access: unscoped, matched: 2, wellFormed: 1},
		{name: "scoped scope-less read without drops serves", access: scoped, matched: 1, wellFormed: 1},
		{name: "scoped scope-named read with a drop serves", access: scoped, scopeID: "pd-prod", matched: 2, wellFormed: 1},
		{name: "empty scoped grant is denied earlier, not here", access: emptyScoped, matched: 2, wellFormed: 1},
		{name: "no survivors is not-found either way", access: scoped, matched: 2, wellFormed: 0, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := anchorDecodeDropFailsScopedRead(tc.access, tc.scopeID, tc.matched, tc.wellFormed); got != tc.want {
				t.Fatalf("anchorDecodeDropFailsScopedRead() = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestDecodeIncidentContextIncidentAnchorDecodability pins the Go side of the
// shared anchor typed-decode predicate: which (schema version, payload,
// source record id) rows the anchor selection keeps. The authorizer CTE
// mirrors exactly these conditions in SQL
// (incidentAnchorTypedDecodePredicate), so a case added here without its SQL
// mirror reopens #11853.
func TestDecodeIncidentContextIncidentAnchorDecodability(t *testing.T) {
	t.Parallel()

	payload := func(fields map[string]any) map[string]any {
		out := map[string]any{
			"provider":             "pagerduty",
			"provider_incident_id": "PABC123",
		}
		for k, v := range fields {
			if v == nil {
				out[k] = nil
			} else {
				out[k] = v
			}
		}
		return out
	}
	deleteKey := func(m map[string]any, key string) map[string]any {
		out := make(map[string]any, len(m))
		for k, v := range m {
			if k != key {
				out[k] = v
			}
		}
		return out
	}

	for _, tc := range []struct {
		name           string
		schemaVersion  string
		payload        map[string]any
		sourceRecordID string
		wantOK         bool
	}{
		{name: "supported major decodes", schemaVersion: "1.0.0", payload: payload(nil), wantOK: true},
		{name: "empty schema version normalizes to major one", schemaVersion: "", payload: payload(nil), wantOK: true},
		{name: "unsupported major drops", schemaVersion: "9.0.0", payload: payload(nil), wantOK: false},
		{name: "dotless version has no major and drops", schemaVersion: "1", payload: payload(nil), wantOK: false},
		{
			name:           "missing identity falls back to source record id",
			schemaVersion:  "1.0.0",
			payload:        deleteKey(payload(nil), "provider_incident_id"),
			sourceRecordID: "PABC123",
			wantOK:         true,
		},
		{
			name:           "missing identity without fallback drops",
			schemaVersion:  "1.0.0",
			payload:        deleteKey(payload(nil), "provider_incident_id"),
			sourceRecordID: "",
			wantOK:         false,
		},
		{
			name:           "null identity falls back to source record id",
			schemaVersion:  "1.0.0",
			payload:        payload(map[string]any{"provider_incident_id": nil}),
			sourceRecordID: "PABC123",
			wantOK:         true,
		},
		{
			name:           "missing provider has no fallback and drops",
			schemaVersion:  "1.0.0",
			payload:        deleteKey(payload(nil), "provider"),
			sourceRecordID: "PABC123",
			wantOK:         false,
		},
		{
			name:          "empty provider is a valid observed value",
			schemaVersion: "1.0.0",
			payload:       payload(map[string]any{"provider": ""}),
			wantOK:        true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, ok := decodeIncidentContextIncident(incidentContextFactRow{
				FactID:         "fact",
				ScopeID:        "pagerduty:account:prod",
				SourceRecordID: tc.sourceRecordID,
				SchemaVersion:  tc.schemaVersion,
				Payload:        tc.payload,
			})
			if ok != tc.wantOK {
				t.Fatalf("decodeIncidentContextIncident() ok = %v, want %v", ok, tc.wantOK)
			}
		})
	}
}
