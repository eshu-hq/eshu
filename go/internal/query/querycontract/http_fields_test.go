// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package querycontract_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func TestWriteSuccessProjectsRequestedFields(t *testing.T) {
	t.Parallel()

	type row struct {
		ID   int    `json:"id"`
		Body string `json:"body"`
	}
	data := map[string]any{"results": []row{{ID: 9007199254740993, Body: "b"}}, "count": 1}
	write := func(target string, envelope bool) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, target, nil)
		if envelope {
			request.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		}
		recorder := httptest.NewRecorder()
		querycontract.WriteSuccess(recorder, request, http.StatusOK, data, nil)
		return recorder
	}
	if got, want := strings.TrimSpace(write("/x?fields=id", false).Body.String()), `{"count":1,"results":[{"id":9007199254740993}]}`; got != want {
		t.Errorf("plain projected = %s, want %s", got, want)
	}
	if got := write("/x?fields=id", true).Body.String(); strings.Contains(got, `"body"`) {
		t.Errorf("envelope projected still carries body: %s", got)
	}
	if got := write("/x", false).Body.String(); !strings.Contains(got, `"body":"b"`) {
		t.Errorf("unprojected response changed: %s", got)
	}
	if got := write("/x?fields=a%3Bb", true); got.Code != http.StatusBadRequest || !strings.Contains(got.Body.String(), "invalid_argument") {
		t.Errorf("malformed fields = %d %s, want 400 invalid_argument", got.Code, got.Body.String())
	}
}
