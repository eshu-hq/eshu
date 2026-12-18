// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/incident/model"
)

// TestIncidentReadsFailClosedOnEmptyScopedGrant pins the store boundary for
// a scoped caller with no grant (PR #11856 review): the handler already
// answers 404 before the store for that caller, but every store read must
// also read nothing on its own, so a future caller that skips the handler
// gate cannot leak evidence. Each read runs over an empty fake database
// that fails any query, and must issue zero queries.
func TestIncidentReadsFailClosedOnEmptyScopedGrant(t *testing.T) {
	t.Parallel()

	incident := model.IncidentContextIncident{ScopeID: "pd:own"}
	incident.Service.ID = "PSVC1"
	incident.Service.Summary = "checkout-api"
	incident.Service.URL = "https://example.pagerduty.com/services/PSVC1"
	anchor := incidentContextFactRow{ScopeID: "pd:own", GenerationID: "g1"}
	filter := model.IncidentContextFilter{ProviderIncidentID: "P1", Limit: 11}

	for _, tc := range []struct {
		name string
		read func(store PostgresIncidentContextStore) (bool, error)
	}{
		{name: "context", read: func(store PostgresIncidentContextStore) (bool, error) {
			_, err := store.ReadIncidentContext(scopedRuntimeContext(nil, nil), filter)
			if !errors.Is(err, model.ErrIncidentContextNotFound) {
				return false, err
			}
			return true, nil
		}},
		{name: "observed routing", read: func(store PostgresIncidentContextStore) (bool, error) {
			got, err := store.readIncidentObservedPagerDutyRouting(scopedRuntimeContext(nil, nil), incident)
			return got == nil, err
		}},
		{name: "applied routing", read: func(store PostgresIncidentContextStore) (bool, error) {
			got, err := store.readIncidentAppliedPagerDutyRouting(scopedRuntimeContext(nil, nil), incident)
			return got == nil, err
		}},
		{name: "declared routing", read: func(store PostgresIncidentContextStore) (bool, error) {
			got, err := store.readIncidentDeclaredPagerDutyRouting(scopedRuntimeContext(nil, nil), incident)
			return got == nil, err
		}},
		{name: "runtime", read: func(store PostgresIncidentContextStore) (bool, error) {
			got, err := store.readIncidentRuntimeEvidence(scopedRuntimeContext(nil, nil), model.IncidentContextFilter{}, incident)
			return got == nil, err
		}},
		{name: "review", read: func(store PostgresIncidentContextStore) (bool, error) {
			got, err := store.readIncidentReviewWorkItemEvidence(scopedRuntimeContext(nil, nil), []model.IncidentContextEvidenceEdge{{
				Slot: model.IncidentSlotCommit, TruthLabel: model.IncidentTruthExact,
				Value: map[string]string{"commit_sha": "abc123"},
			}})
			return got == nil, err
		}},
		{name: "coverage warnings", read: func(store PostgresIncidentContextStore) (bool, error) {
			got, err := store.readIncidentRoutingCoverageWarnings(scopedRuntimeContext(nil, nil), incident)
			return got == nil, err
		}},
		{name: "related changes", read: func(store PostgresIncidentContextStore) (bool, error) {
			got, truncated, err := store.readIncidentChangeCandidates(scopedRuntimeContext(nil, nil), filter, incident, anchor)
			return got == nil && !truncated, err
		}},
		{name: "timeline", read: func(store PostgresIncidentContextStore) (bool, error) {
			got, truncated, err := store.readIncidentTimeline(scopedRuntimeContext(nil, nil), filter, anchor)
			return got == nil && !truncated, err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db, recorder := openIncidentContextStoreTestDB(t, nil)
			empty, err := tc.read(NewStore(db))
			if err != nil || !empty {
				t.Fatalf("read = empty %v, err %v; want an empty answer and no error", empty, err)
			}
			if len(recorder.queries) != 0 {
				t.Fatalf("queries = %d, want 0", len(recorder.queries))
			}
		})
	}
}
