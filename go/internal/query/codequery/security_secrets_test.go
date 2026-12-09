// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
)

type hardcodedSecretInvestigationContentStore struct {
	content.FakePortContentStore
	rows     []HardcodedSecretFindingRow
	requests []HardcodedSecretInvestigationRequest
}

func (s *hardcodedSecretInvestigationContentStore) InvestigateHardcodedSecrets(
	_ context.Context,
	req HardcodedSecretInvestigationRequest,
) ([]HardcodedSecretFindingRow, error) {
	s.requests = append(s.requests, req)
	return append([]HardcodedSecretFindingRow(nil), s.rows...), nil
}

func TestHandleHardcodedSecretInvestigationReturnsRedactedPromptPacket(t *testing.T) {
	t.Parallel()

	store := &hardcodedSecretInvestigationContentStore{
		rows: []HardcodedSecretFindingRow{
			{
				RepoID:       "repo-1",
				RelativePath: "cmd/api/config.go",
				Language:     "go",
				LineNumber:   42,
				LineText:     `apiToken := "sk_live_1234567890abcdef"`,
				FindingKind:  "api_token",
				Confidence:   "high",
				Severity:     "high",
			},
			{
				RepoID:       "repo-1",
				RelativePath: "cmd/api/config_test.go",
				Language:     "go",
				LineNumber:   7,
				LineText:     `password := "example-password"`,
				FindingKind:  "password_literal",
				Confidence:   "medium",
				Severity:     "medium",
				Suppressed:   true,
				Suppressions: []string{"test_file"},
			},
		},
	}
	handler := &CodeHandler{Content: store, Profile: ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v0/code/security/secrets/investigate",
		bytes.NewBufferString(`{"repo_id":"repo-1","limit":1,"include_suppressed":true}`),
	)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d body=%s", got, want, w.Body.String())
	}
	if got, want := len(store.requests), 1; got != want {
		t.Fatalf("investigate calls = %d, want %d", got, want)
	}
	if got, want := store.requests[0].RepoID, "repo-1"; got != want {
		t.Fatalf("repo_id = %q, want %q", got, want)
	}
	if got, want := store.requests[0].Limit, 2; got != want {
		t.Fatalf("probe limit = %d, want %d", got, want)
	}

	var envelope ResponseEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("json.Unmarshal() error = %v, want nil", err)
	}
	if got, want := envelope.Truth.Capability, "security.hardcoded_secrets"; got != want {
		t.Fatalf("truth.capability = %q, want %q", got, want)
	}
	data, ok := envelope.Data.(map[string]any)
	if !ok {
		t.Fatalf("data type = %T, want map", envelope.Data)
	}
	if got, want := data["truncated"], true; got != want {
		t.Fatalf("truncated = %#v, want %#v", got, want)
	}
	findings := data["findings"].([]any)
	if got, want := len(findings), 1; got != want {
		t.Fatalf("findings length = %d, want %d", got, want)
	}
	first := findings[0].(map[string]any)
	excerpt := first["redacted_excerpt"].(string)
	if strings.Contains(excerpt, "sk_live_1234567890abcdef") {
		t.Fatalf("redacted_excerpt leaked secret: %q", excerpt)
	}
	if !strings.Contains(excerpt, "[REDACTED]") {
		t.Fatalf("redacted_excerpt = %q, want redaction marker", excerpt)
	}
	if got, want := first["finding_kind"], "api_token"; got != want {
		t.Fatalf("finding_kind = %#v, want %#v", got, want)
	}
	sourceHandle := first["source_handle"].(map[string]any)
	if got, want := sourceHandle["repo_id"], "repo-1"; got != want {
		t.Fatalf("source_handle.repo_id = %#v, want %#v", got, want)
	}
	coverage := data["coverage"].(map[string]any)
	if got, want := coverage["query_shape"], "content_secret_investigation"; got != want {
		t.Fatalf("coverage.query_shape = %#v, want %#v", got, want)
	}
	if got, want := coverage["suppressed_count"], float64(1); got != want {
		t.Fatalf("coverage.suppressed_count = %#v, want %#v", got, want)
	}
}

func TestHandleHardcodedSecretInvestigationRejectsHugeOffset(t *testing.T) {
	t.Parallel()

	handler := &CodeHandler{Content: &hardcodedSecretInvestigationContentStore{}, Profile: ProfileLocalAuthoritative}
	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v0/code/security/secrets/investigate",
		bytes.NewBufferString(`{"offset":10001}`),
	)
	w := httptest.NewRecorder()

	handler.handleHardcodedSecretInvestigation(w, req)

	if got, want := w.Code, http.StatusBadRequest; got != want {
		t.Fatalf("status = %d, want %d body=%s", got, want, w.Body.String())
	}
}

func TestHandleHardcodedSecretInvestigationCanonicalPagination(t *testing.T) {
	t.Parallel()

	row := func(line int) HardcodedSecretFindingRow {
		return HardcodedSecretFindingRow{
			RepoID:       "repo-1",
			RelativePath: "config.py",
			Language:     "python",
			LineNumber:   line,
			LineText:     `API_TOKEN = "sk_live_1234567890abcdef"`,
			FindingKind:  "api_token",
			Confidence:   "high",
			Severity:     "high",
		}
	}

	cases := []struct {
		name      string
		body      string
		rows      []HardcodedSecretFindingRow
		wantRet   int
		wantTotal int
		wantAcc   string
		wantPages int
		wantPage  int
		wantMore  bool
		wantNext  int
	}{
		{name: "empty", body: `{"limit":2,"offset":0}`, rows: nil, wantRet: 0, wantTotal: 0, wantAcc: "exact", wantPages: 0, wantPage: 1, wantMore: false},
		{name: "exact multiple single page", body: `{"limit":2,"offset":0}`, rows: []HardcodedSecretFindingRow{row(1), row(2)}, wantRet: 2, wantTotal: 2, wantAcc: "exact", wantPages: 1, wantPage: 1, wantMore: false},
		{name: "truncated first page uses lower_bound", body: `{"limit":2,"offset":0}`, rows: []HardcodedSecretFindingRow{row(1), row(2), row(3)}, wantRet: 2, wantTotal: 3, wantAcc: "lower_bound", wantPages: 2, wantPage: 1, wantMore: true, wantNext: 2},
		{name: "terminal second page is exact", body: `{"limit":2,"offset":2}`, rows: []HardcodedSecretFindingRow{row(3)}, wantRet: 1, wantTotal: 3, wantAcc: "exact", wantPages: 2, wantPage: 2, wantMore: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := &hardcodedSecretInvestigationContentStore{rows: tc.rows}
			handler := &CodeHandler{Content: store, Profile: ProfileLocalAuthoritative}
			req := httptest.NewRequest(http.MethodPost, "/api/v0/code/security/secrets/investigate", bytes.NewBufferString(tc.body))
			req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
			w := httptest.NewRecorder()
			handler.handleHardcodedSecretInvestigation(w, req)

			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
			}
			var env ResponseEnvelope
			if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			data := env.Data.(map[string]any)
			p := data["pagination"].(map[string]any)
			if p["mode"] != "offset" || int(p["returned"].(float64)) != tc.wantRet ||
				int(p["total_count"].(float64)) != tc.wantTotal || p["total_count_accuracy"] != tc.wantAcc ||
				int(p["total_pages"].(float64)) != tc.wantPages || int(p["current_page"].(float64)) != tc.wantPage ||
				p["has_more"] != tc.wantMore {
				t.Fatalf("pagination = %#v, want ret=%d total=%d acc=%s pages=%d page=%d more=%v",
					p, tc.wantRet, tc.wantTotal, tc.wantAcc, tc.wantPages, tc.wantPage, tc.wantMore)
			}
			if tc.wantMore {
				nextArgs := p["next_args"].(map[string]any)
				if int(nextArgs["offset"].(float64)) != tc.wantNext {
					t.Fatalf("next_args.offset = %#v, want %d", nextArgs, tc.wantNext)
				}
			} else if _, has := p["next_args"]; has {
				t.Fatalf("expected omitted next_args, got %#v", p["next_args"])
			}
		})
	}
}
