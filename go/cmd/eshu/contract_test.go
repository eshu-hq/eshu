// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"errors"
	"net/http"
	"testing"
)

func TestTraceExitCodeContract(t *testing.T) {
	t.Parallel()

	cases := []struct {
		code string
		want int
	}{
		{code: "ambiguous", want: 3},
		{code: "index_building", want: 4},
		{code: "stale", want: 4},
		{code: "capability_degraded", want: 5},
		{code: "partial", want: 5},
		{code: "unsupported_capability", want: 6},
		{code: "invalid_argument", want: 2},
		{code: "not_found", want: 2},
		{code: "scope_not_found", want: 2},
		{code: "  index_building  ", want: 4},
		{code: "backend_unavailable", want: 1},
		{code: "api_error", want: 1},
		{code: "", want: 1},
	}
	for _, tc := range cases {
		if got := traceExitCode(tc.code); got != tc.want {
			t.Errorf("traceExitCode(%q) = %d, want %d", tc.code, got, tc.want)
		}
	}
}

func TestTraceErrorCodeFromTransportContract(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		err  error
		want string
	}{
		{name: "nil error", err: nil, want: "api_error"},
		{name: "connection refused", err: errors.New("dial tcp 127.0.0.1:8080: connect: connection refused"), want: "backend_unavailable"},
		{name: "request failed", err: errors.New("request failed: context deadline exceeded"), want: "backend_unavailable"},
		{name: "message beats status", err: &apiHTTPError{StatusCode: http.StatusBadRequest, Body: "connection refused"}, want: "backend_unavailable"},
		{name: "status 400", err: &apiHTTPError{StatusCode: http.StatusBadRequest, Body: "bad selector"}, want: "invalid_argument"},
		{name: "status 404", err: &apiHTTPError{StatusCode: http.StatusNotFound, Body: "no such component"}, want: "not_found"},
		{name: "status 501", err: &apiHTTPError{StatusCode: http.StatusNotImplemented, Body: "unsupported"}, want: "unsupported_capability"},
		{name: "status 503", err: &apiHTTPError{StatusCode: http.StatusServiceUnavailable, Body: "down"}, want: "backend_unavailable"},
		{name: "status 500 default", err: &apiHTTPError{StatusCode: http.StatusInternalServerError, Body: "boom"}, want: "api_error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := traceErrorCodeFromTransport(tc.err); got != tc.want {
				t.Fatalf("traceErrorCodeFromTransport(%v) = %q, want %q", tc.err, got, tc.want)
			}
		})
	}
}
