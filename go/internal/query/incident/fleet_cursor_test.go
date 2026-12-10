// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestFleetIncidentCursorRoundTripWithAndWithoutCreatedAt(t *testing.T) {
	t.Parallel()

	ts := time.Date(2026, 12, 10, 15, 4, 5, 123456000, time.UTC)
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	match := FleetIncidentMatch{
		Provider: "pagerduty",
		Status:   "triggered",
		Since:    &since,
	}

	// Non-NULL created_at preserves sub-second precision.
	tokWithTS, err := encodeIncidentFleetCursor(match, FleetIncidentKeyset{
		CreatedAt:  &ts,
		IncidentID: "PINC-1",
		Provider:   "pagerduty",
		ScopeID:    "pd:prod",
	})
	if err != nil {
		t.Fatalf("encodeIncidentFleetCursor(non-null): %v", err)
	}
	gotWithTS, err := decodeIncidentFleetCursor(tokWithTS, match)
	if err != nil {
		t.Fatalf("decodeIncidentFleetCursor(non-null): %v", err)
	}
	if gotWithTS.CreatedAt == nil || !gotWithTS.CreatedAt.Equal(ts) {
		t.Fatalf("decoded CreatedAt = %v, want %v", gotWithTS.CreatedAt, ts)
	}
	if gotWithTS.IncidentID != "PINC-1" || gotWithTS.Provider != "pagerduty" || gotWithTS.ScopeID != "pd:prod" {
		t.Fatalf("decoded keyset = %+v, want PINC-1/pagerduty/pd:prod", gotWithTS)
	}

	// NULL created_at round-trips as nil.
	tokNull, err := encodeIncidentFleetCursor(match, FleetIncidentKeyset{
		CreatedAt:  nil,
		IncidentID: "PINC-NULL",
		Provider:   "pagerduty",
		ScopeID:    "pd:prod",
	})
	if err != nil {
		t.Fatalf("encodeIncidentFleetCursor(null): %v", err)
	}
	gotNull, err := decodeIncidentFleetCursor(tokNull, match)
	if err != nil {
		t.Fatalf("decodeIncidentFleetCursor(null): %v", err)
	}
	if gotNull.CreatedAt != nil {
		t.Fatalf("decoded CreatedAt = %v, want nil", gotNull.CreatedAt)
	}
	if gotNull.IncidentID != "PINC-NULL" {
		t.Fatalf("decoded IncidentID = %q, want PINC-NULL", gotNull.IncidentID)
	}
}

func TestFleetIncidentCursorRejectsTamperingAndFilterMismatch(t *testing.T) {
	t.Parallel()

	ts := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)
	match := FleetIncidentMatch{Provider: "pagerduty", Status: "triggered"}
	valid, err := encodeIncidentFleetCursor(match, FleetIncidentKeyset{
		CreatedAt:  &ts,
		IncidentID: "PINC-1",
		Provider:   "pagerduty",
		ScopeID:    "pd:prod",
	})
	if err != nil {
		t.Fatalf("encodeIncidentFleetCursor: %v", err)
	}

	// Filter mismatch must fail closed.
	other := match
	other.Status = "resolved"
	if _, err := decodeIncidentFleetCursor(valid, other); !errors.Is(err, errBadFleetCursor) {
		t.Fatalf("filter mismatch err = %v, want errBadFleetCursor", err)
	}

	digest := incidentFilterDigest(match)
	tampered := []struct {
		name  string
		token string
	}{
		{"empty", ""},
		{"not-base64", "%%%not-valid%%%"},
		{"oversized", strings.Repeat("a", fleetCursorMaxLength+1)},
		{"unknown-field", base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"k":"incidents","f":"` + digest + `","hc":false,"i":"1","p":"pagerduty","s":"sc","extra":true}`))},
		{"trailing-json", base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"k":"incidents","f":"` + digest + `","hc":false,"i":"1","p":"pagerduty","s":"sc"}{}`))},
		{"wrong-version", base64.RawURLEncoding.EncodeToString([]byte(`{"v":2,"k":"incidents","f":"` + digest + `","hc":false,"i":"1","p":"pagerduty","s":"sc"}`))},
		{"wrong-kind", base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"k":"entities","f":"` + digest + `","hc":false,"i":"1","p":"pagerduty","s":"sc"}`))},
		{"has-created-at-empty-ts", base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"k":"incidents","f":"` + digest + `","hc":true,"i":"1","p":"pagerduty","s":"sc"}`))},
		{"no-created-at-with-ts", base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"k":"incidents","f":"` + digest + `","hc":false,"c":"2026-12-10T15:00:00Z","i":"1","p":"pagerduty","s":"sc"}`))},
		{"bad-timestamp", base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"k":"incidents","f":"` + digest + `","hc":true,"c":"not-a-time","i":"1","p":"pagerduty","s":"sc"}`))},
	}
	for _, tc := range tampered {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := decodeIncidentFleetCursor(tc.token, match); !errors.Is(err, errBadFleetCursor) {
				t.Fatalf("%s: err = %v, want errBadFleetCursor", tc.name, err)
			}
		})
	}
}

func TestFleetEntityCursorRoundTripAndCrossEndpointRejection(t *testing.T) {
	t.Parallel()

	svcMatch := FleetEntityMatch{
		EntityKinds: []string{FleetEntityKindService, FleetEntityKindBusinessService},
		TeamID:      "PTEAM1",
	}
	tok, err := encodeEntityFleetCursor(svcMatch, FleetEntityKeyset{
		EntityKind: FleetEntityKindService,
		Name:       "checkout-api",
		EntityID:   "PSVC1",
		ScopeID:    "pd:prod",
	})
	if err != nil {
		t.Fatalf("encodeEntityFleetCursor: %v", err)
	}
	got, err := decodeEntityFleetCursor(tok, svcMatch)
	if err != nil {
		t.Fatalf("decodeEntityFleetCursor: %v", err)
	}
	if got.EntityKind != FleetEntityKindService || got.Name != "checkout-api" || got.EntityID != "PSVC1" || got.ScopeID != "pd:prod" {
		t.Fatalf("decoded keyset = %+v", got)
	}

	// Replaying a services cursor on escalation policies must fail closed.
	epMatch := FleetEntityMatch{
		EntityKinds: []string{FleetEntityKindEscalationPolicy},
		TeamID:      "PTEAM1",
	}
	if _, err := decodeEntityFleetCursor(tok, epMatch); !errors.Is(err, errBadFleetCursor) {
		t.Fatalf("cross-endpoint replay err = %v, want errBadFleetCursor", err)
	}

	// Replaying an entity cursor on incidents must fail closed.
	if _, err := decodeIncidentFleetCursor(tok, FleetIncidentMatch{TeamID: "PTEAM1"}); !errors.Is(err, errBadFleetCursor) {
		t.Fatalf("entity cursor on incident decoder err = %v, want errBadFleetCursor", err)
	}
}
