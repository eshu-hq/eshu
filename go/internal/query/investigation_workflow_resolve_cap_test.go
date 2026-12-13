// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func postInvestigationWorkflowResolve(t *testing.T, keys int) *httptest.ResponseRecorder {
	t.Helper()
	missing := make([]string, 0, keys)
	for i := 0; i < keys; i++ {
		missing = append(missing, fmt.Sprintf("unknown_evidence_%04d", i))
	}
	payload, err := json.Marshal(investigationWorkflowResolveRequest{
		WorkflowID:      "guided_vulnerable_dependency",
		Inputs:          map[string]string{"subject": "pkg:npm/example@1.0.0"},
		MissingEvidence: missing,
	})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	mux := http.NewServeMux()
	router := &APIRouter{
		InvestigationWorkflows: &InvestigationWorkflowHandler{Profile: ProfileProduction},
	}
	router.Mount(mux)
	req := httptest.NewRequest(http.MethodPost, "/api/v0/investigation-workflows/resolve", bytes.NewReader(payload))
	req.Header.Set("Accept", EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestInvestigationWorkflowResolveRejectsOversizedMissingEvidence(t *testing.T) {
	t.Parallel()

	rec := postInvestigationWorkflowResolve(t, investigationWorkflowMaxMissingEvidence+1)
	if got, want := rec.Code, http.StatusBadRequest; got != want {
		t.Fatalf("status = %d, want %d; body=%s", got, want, rec.Body.String())
	}
	var envelope ResponseEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	if envelope.Error == nil || envelope.Error.Code != ErrorCodeInvalidArgument {
		t.Fatalf("error = %+v, want invalid_argument", envelope.Error)
	}
	if got, want := envelope.Error.Capability, CapabilityInvestigationWorkflows; got != want {
		t.Fatalf("error capability = %q, want %q", got, want)
	}
}

func TestInvestigationWorkflowResolveAcceptsMissingEvidenceAtCap(t *testing.T) {
	t.Parallel()

	rec := postInvestigationWorkflowResolve(t, investigationWorkflowMaxMissingEvidence)
	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body=%s", got, want, rec.Body.String())
	}
	var envelope struct {
		Data struct {
			Resolved ResolvedInvestigationWorkflow `json:"resolved"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	if got, want := len(envelope.Data.Resolved.UnmatchedMissingEvidence), investigationWorkflowMaxMissingEvidence; got != want {
		t.Fatalf("len(unmatched_missing_evidence) = %d, want %d", got, want)
	}
}
