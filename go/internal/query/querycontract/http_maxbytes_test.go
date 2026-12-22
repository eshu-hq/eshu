// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package querycontract

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestReadJSONBoundsBodyAtOneMiB pins issue #10203 finding L5: ReadJSON and
// ReadJSONPositiveLimit cap the request body at 1 MiB (the sibling intake
// plane bound) and surface the overflow as a wrapped *http.MaxBytesError so
// callers can detect it with errors.As, while bodies at or under the cap
// decode exactly as before.
func TestReadJSONBoundsBodyAtOneMiB(t *testing.T) {
	t.Parallel()

	type request struct {
		Value string `json:"value"`
		Limit int    `json:"limit"`
	}
	body := func(pad int) string {
		return `{"value":"` + strings.Repeat("a", pad) + `","limit":5}`
	}

	oversized := body(1 << 20)
	for _, tc := range []struct {
		name string
		read func(*http.Request, any) error
	}{
		{name: "ReadJSON", read: ReadJSON},
		{name: "ReadJSONPositiveLimit", read: ReadJSONPositiveLimit},
	} {
		tc := tc
		t.Run(tc.name+" oversized", func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(oversized))
			var got request
			err := tc.read(req, &got)
			if err == nil {
				t.Fatal("oversized body decoded without error, want a MaxBytesError failure")
			}
			var maxBytesErr *http.MaxBytesError
			if !errors.As(err, &maxBytesErr) {
				t.Fatalf("oversized body error = %v, want it to wrap *http.MaxBytesError", err)
			}
		})
		t.Run(tc.name+" within cap", func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(body((1<<20)-512)))
			var got request
			if err := tc.read(req, &got); err != nil {
				t.Fatalf("within-cap body error = %v, want nil", err)
			}
			if got.Limit != 5 {
				t.Fatalf("decoded limit = %d, want 5", got.Limit)
			}
		})
	}
}
