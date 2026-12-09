// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package report

import (
	"errors"
	"net/url"
	"strings"
	"testing"
)

// TestRequestErrorWithoutURLPassesThroughTransportErrors pins the
// non-URL-error branch: when the failure is not a *url.Error at all, the
// transport error itself is the answer and returns unchanged — no prefix
// that would displace it.
func TestRequestErrorWithoutURLPassesThroughTransportErrors(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("dial tcp: connection refused")
	if got := requestErrorWithoutURL(sentinel, "/v1/query"); got != sentinel {
		t.Fatalf("requestErrorWithoutURL(non-URL error) = %v, want the identical error", got)
	}
}

// TestRequestErrorWithoutURLKeepsTransportCauseWrapped pins the transport-failure
// branch: a non-parse *url.Error keeps its cause wrapped (so errors.As still
// finds the *url.Error) and names the operation for the reader.
func TestRequestErrorWithoutURLKeepsTransportCauseWrapped(t *testing.T) {
	t.Parallel()

	cause := errors.New("connection refused")
	got := requestErrorWithoutURL(&url.Error{
		Op:  "Post",
		URL: "https://example.invalid/api/v0/x",
		Err: cause,
	}, "/api/v0/x")
	if got == nil {
		t.Fatal("requestErrorWithoutURL() = nil, want an error")
	}
	if !strings.HasPrefix(got.Error(), "Post ") {
		t.Errorf("requestErrorWithoutURL() = %q, want it to name the Post operation", got)
	}
	if !strings.Contains(got.Error(), "connection refused") {
		t.Errorf("requestErrorWithoutURL() = %q, want the transport cause preserved", got)
	}
	if !errors.Is(got, cause) {
		t.Errorf("requestErrorWithoutURL() = %v, want the transport cause preserved for errors.Is", got)
	}
}
