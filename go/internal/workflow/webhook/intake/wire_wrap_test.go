// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intake

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAWSAndGCPToTriggerWrapValidationCause(t *testing.T) {
	t.Parallel()

	t.Run("aws toTrigger wraps errInvalidTrigger and validation error", func(t *testing.T) {
		t.Parallel()
		_, err := (AWSIntakeRequest{APIVersion: APIVersionV1}).toTrigger()
		if err == nil {
			t.Fatal("AWSIntakeRequest.toTrigger() error = nil, want invalid trigger error")
		}
		if !errors.Is(err, errInvalidTrigger) {
			t.Fatalf("AWSIntakeRequest.toTrigger() error = %v, want errors.Is(errInvalidTrigger)", err)
		}
		multi, ok := err.(interface{ Unwrap() []error })
		if !ok {
			t.Fatalf("AWSIntakeRequest.toTrigger() error = %T (%v), want multi-wrapped error preserving inner validation cause", err, err)
		}
		unwrapped := multi.Unwrap()
		if len(unwrapped) != 2 || unwrapped[1] == nil || !strings.Contains(unwrapped[1].Error(), "event_id") {
			t.Fatalf("AWSIntakeRequest.toTrigger() unwrapped = %#v, want [errInvalidTrigger, validation error]", unwrapped)
		}
	})

	t.Run("gcp toTrigger wraps errInvalidTrigger and validation error", func(t *testing.T) {
		t.Parallel()
		_, err := (GCPIntakeRequest{APIVersion: APIVersionV1}).toTrigger()
		if err == nil {
			t.Fatal("GCPIntakeRequest.toTrigger() error = nil, want invalid trigger error")
		}
		if !errors.Is(err, errInvalidTrigger) {
			t.Fatalf("GCPIntakeRequest.toTrigger() error = %v, want errors.Is(errInvalidTrigger)", err)
		}
		multi, ok := err.(interface{ Unwrap() []error })
		if !ok {
			t.Fatalf("GCPIntakeRequest.toTrigger() error = %T (%v), want multi-wrapped error preserving inner validation cause", err, err)
		}
		unwrapped := multi.Unwrap()
		if len(unwrapped) != 2 || unwrapped[1] == nil || !strings.Contains(unwrapped[1].Error(), "event_id") {
			t.Fatalf("GCPIntakeRequest.toTrigger() unwrapped = %#v, want [errInvalidTrigger, validation error]", unwrapped)
		}
	})
}

func TestInvalidAWSAndGCPTriggersKeepHTTP400InvalidTriggerStatus(t *testing.T) {
	t.Parallel()

	stores := testStores()
	server := NewServer(ServerConfig{Token: "core-intake-token"}, stores.stores())
	mux := server.Mux()

	for _, path := range []string{"/api/v1/webhook/intake/aws", "/api/v1/webhook/intake/gcp"} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader([]byte(`{"api_version":"v1"}`)))
			req.Header.Set("Authorization", "Bearer core-intake-token")
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("POST %s = %d, want 400 (body=%s)", path, rec.Code, rec.Body.String())
			}
			var decoded map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
				t.Fatalf("decode response body: %v", err)
			}
			if decoded["code"] != codeInvalidTrigger {
				t.Fatalf("POST %s code = %#v, want %q", path, decoded["code"], codeInvalidTrigger)
			}
		})
	}
}
