// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
)

type pagedStubDeployableUnitResponder struct {
	stubDeployableUnitPacketResponder
	gotPagination *pagination.Metadata
}

func (s *pagedStubDeployableUnitResponder) RespondDeployableUnitPacketPage(
	w http.ResponseWriter,
	r *http.Request,
	decisions []packet.AdmissionDecisionResult,
	subject map[string]string,
	truth *querycontract.TruthEnvelope,
	pg pagination.Metadata,
) {
	s.RespondDeployableUnitPacket(w, r, decisions, subject, truth)
	s.gotPagination = &pg
	w.WriteHeader(http.StatusOK)
}

func TestAdmissionDecisionsAndDeployableUnitPacketPagination(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	store := &recordingDeployableUnitDecisionStore{
		rows: []AdmissionDecisionReadRow{
			{DecisionID: "d1", Domain: "deployable_unit", State: "admitted", ScopeID: "scope-1", GenerationID: "gen-1", DecidedAt: now, UpdatedAt: now},
			{DecisionID: "d2", Domain: "deployable_unit", State: "admitted", ScopeID: "scope-1", GenerationID: "gen-1", DecidedAt: now, UpdatedAt: now},
			{DecisionID: "d3", Domain: "deployable_unit", State: "admitted", ScopeID: "scope-1", GenerationID: "gen-1", DecidedAt: now, UpdatedAt: now},
		},
	}
	responder := &pagedStubDeployableUnitResponder{}
	handler := &Handler{
		AdmissionDecisions: store,
		PacketResponder:    responder,
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	// Negative offset on admission-decisions returns 400.
	badRec := httptest.NewRecorder()
	mux.ServeHTTP(badRec, httptest.NewRequest(http.MethodGet, "/api/v0/evidence/admission-decisions?domain=deployable_unit&scope_id=scope-1&generation_id=gen-1&offset=-1", nil))
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("admission-decisions negative offset status = %d, want 400", badRec.Code)
	}

	// Offset + limit+1 probe on admission-decisions emits offset, next_offset, and pagination.
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/evidence/admission-decisions?domain=deployable_unit&scope_id=scope-1&generation_id=gen-1&limit=2&offset=1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("admission-decisions status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if store.lastFilter.Limit != 3 || store.lastFilter.Offset != 1 {
		t.Fatalf("store filter limit=%d offset=%d, want 3, 1", store.lastFilter.Limit, store.lastFilter.Offset)
	}
	var decPayload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &decPayload); err != nil {
		t.Fatalf("decode admission-decisions: %v", err)
	}
	if decPayload["offset"] != float64(1) || decPayload["truncated"] != true || decPayload["next_offset"] != float64(3) {
		t.Fatalf("unexpected admission-decisions pagination fields: %#v", decPayload)
	}
	if pg, ok := decPayload["pagination"].(map[string]any); !ok || pg["mode"] != "offset" || pg["has_more"] != true {
		t.Fatalf("unexpected admission-decisions pagination: %#v", decPayload["pagination"])
	}

	// Deployable-unit packet: rejects bad limit/offset and passes pagination metadata to responder.
	for _, bad := range []string{"&limit=201", "&offset=-1"} {
		r := httptest.NewRecorder()
		mux.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/api/v0/investigations/deployable-unit/packet?scope_id=scope-1&generation_id=gen-1"+bad, nil))
		if r.Code != http.StatusBadRequest {
			t.Fatalf("deployable-unit packet %s status = %d, want 400", bad, r.Code)
		}
	}

	pktRec := httptest.NewRecorder()
	mux.ServeHTTP(pktRec, httptest.NewRequest(http.MethodGet, "/api/v0/investigations/deployable-unit/packet?scope_id=scope-1&generation_id=gen-1&limit=2&offset=1", nil))
	if pktRec.Code != http.StatusOK {
		t.Fatalf("deployable-unit packet status = %d, want 200: %s", pktRec.Code, pktRec.Body.String())
	}
	if responder.gotPagination == nil || !responder.gotPagination.HasMore || responder.gotPagination.Returned != 2 || responder.gotPagination.Limit != 2 {
		t.Fatalf("unexpected packet pagination: %#v", responder.gotPagination)
	}
}
