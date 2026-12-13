// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package querycontract

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestReadJSONPositiveLimit proves an explicit JSON limit below 1 is refused
// while an omitted or null limit decodes untouched, so the route default
// still applies, and that strict decoding is unchanged.
func TestReadJSONPositiveLimit(t *testing.T) {
	t.Parallel()

	type request struct {
		RepoID string `json:"repo_id"`
		Limit  int    `json:"limit"`
	}
	for _, tc := range []struct {
		name      string
		body      string
		wantErr   error
		wantLimit int
		anyErr    bool
	}{
		{name: "explicit zero", body: `{"repo_id":"r","limit":0}`, wantErr: ErrLimitBelowMinimum},
		{name: "negative", body: `{"limit":-3}`, wantErr: ErrLimitBelowMinimum},
		{name: "omitted", body: `{"repo_id":"r"}`},
		{name: "null", body: `{"limit":null}`},
		{name: "positive", body: `{"limit":7}`, wantLimit: 7},
		{name: "unknown field", body: `{"limit":7,"bogus":1}`, anyErr: true},
		{name: "trailing data", body: `{"limit":7} {}`, anyErr: true},
	} {
		req := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(tc.body))
		var got request
		err := ReadJSONPositiveLimit(req, &got)
		switch {
		case tc.anyErr:
			if err == nil {
				t.Errorf("%s: err = nil, want a strict decode error", tc.name)
			}
		case tc.wantErr != nil:
			if !errors.Is(err, tc.wantErr) || err.Error() != "limit must be >= 1" {
				t.Errorf("%s: err = %v, want %v", tc.name, err, tc.wantErr)
			}
		default:
			if err != nil || got.Limit != tc.wantLimit {
				t.Errorf("%s: err = %v limit = %d, want nil and %d", tc.name, err, got.Limit, tc.wantLimit)
			}
		}
	}
}
