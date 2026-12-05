// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/coreserve"
)

const (
	serviceReportComposeRoute = "/api/v0/service/report/compose"
	eshuEnvelopeMIME          = "application/eshu.envelope+json"
	maxServiceReportBodyBytes = 1 << 20
)

func serveComposeMux(
	t *testing.T,
	mux http.Handler,
	method, target string,
	body []byte,
	accept string,
) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func mountServiceReportComposeMux(t *testing.T) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := coreserve.MountServiceReportCompose(mux); err != nil {
		t.Fatalf("MountServiceReportCompose(mux) = %v; want nil", err)
	}
	return mux
}

func sampleComposePayload(t *testing.T, withSupplyChain bool) []byte {
	t.Helper()
	truth := map[string]any{
		"level": "exact",
		"basis": "authoritative_graph",
		"freshness": map[string]any{
			"state": "fresh",
		},
	}
	payload := map[string]any{
		"dossier": map[string]any{
			"service": map[string]any{
				"name": "checkout",
				"id":   "svc-1",
			},
		},
		"truth": truth,
	}
	if withSupplyChain {
		payload["supply_chain"] = map[string]any{
			"inventory": []any{"pkg-a"},
		}
		payload["supply_chain_truth"] = truth
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal compose payload: %v", err)
	}
	return raw
}

// TestMountServiceReportComposeNilMux pins core's nil-mux refusal on the
// exported forwarder: a nil mux returns a non-nil error.
func TestMountServiceReportComposeNilMux(t *testing.T) {
	t.Parallel()
	if err := coreserve.MountServiceReportCompose(nil); err == nil {
		t.Fatal("MountServiceReportCompose(nil) = nil; want a non-nil error")
	}
}

// TestMountServiceReportComposeTwicePanics proves the forwarder registers
// core's own pattern directly on mux, so mounting twice collides.
func TestMountServiceReportComposeTwicePanics(t *testing.T) {
	t.Parallel()
	mux := mountServiceReportComposeMux(t)
	defer func() {
		if recover() == nil {
			t.Fatal("second MountServiceReportCompose(mux) did not panic")
		}
	}()
	_ = coreserve.MountServiceReportCompose(mux)
}

// TestMountServiceReportComposeRouteAndMethodIsolation proves the forwarder
// exposes ONLY POST /api/v0/service/report/compose: GET on that route answers
// 405, while the other four CLI-support routes plus /readyz and
// /api/v0/surface-inventory stay 404.
func TestMountServiceReportComposeRouteAndMethodIsolation(t *testing.T) {
	t.Parallel()
	mux := mountServiceReportComposeMux(t)

	getCompose := serveComposeMux(t, mux, http.MethodGet, serviceReportComposeRoute, nil, eshuEnvelopeMIME)
	if getCompose.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET %s = %d; want 405; body=%s", serviceReportComposeRoute, getCompose.Code, getCompose.Body.String())
	}

	unmountedRoutes := []struct {
		method string
		path   string
		body   []byte
	}{
		{http.MethodPost, "/api/v0/investigation/packet/render", []byte(`{}`)},
		{http.MethodPost, "/api/v0/report/bundle/capture", []byte(`{}`)},
		{http.MethodPost, "/api/v0/report/bundle/validate", []byte(`{}`)},
		{http.MethodPost, "/api/v0/answer-quality/score", []byte(`{}`)},
		{http.MethodGet, "/readyz", nil},
		{http.MethodGet, "/api/v0/surface-inventory", nil},
	}
	for _, tc := range unmountedRoutes {
		t.Run(tc.method+"_"+tc.path, func(t *testing.T) {
			t.Parallel()
			rec := serveComposeMux(t, mux, tc.method, tc.path, tc.body, eshuEnvelopeMIME)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s %s = %d; want 404; body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
			}
		})
	}
}

// TestMountServiceReportComposeServeContract exercises the real compose
// handler through coreserve: 200 plain JSON and envelope negotiation,
// missing-dossier 400, unknown-field 400, trailing-JSON 400, and >1 MiB 413.
func TestMountServiceReportComposeServeContract(t *testing.T) {
	t.Parallel()
	mux := mountServiceReportComposeMux(t)
	validBody := sampleComposePayload(t, false)
	validWithSupplyChain := sampleComposePayload(t, true)

	oversizeRaw, err := json.Marshal(map[string]any{
		"dossier": map[string]any{
			"service": map[string]any{"name": "checkout", "id": "svc-1"},
			"pad":     strings.Repeat("z", maxServiceReportBodyBytes+1),
		},
	})
	if err != nil {
		t.Fatalf("marshal oversize payload: %v", err)
	}

	t.Run("200_plain_json", func(t *testing.T) {
		t.Parallel()
		rec := serveComposeMux(t, mux, http.MethodPost, serviceReportComposeRoute, validBody, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; want 200; body=%s", rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
			t.Fatalf("Content-Type = %q; want application/json; charset=utf-8", ct)
		}
		var report struct {
			Schema    string         `json:"schema"`
			Supported bool           `json:"supported"`
			Truth     map[string]any `json:"truth"`
			Sections  []any          `json:"sections"`
			Data      any            `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
			t.Fatalf("decode plain report: %v; body=%s", err, rec.Body.String())
		}
		if report.Data != nil {
			t.Fatalf("plain response unexpectedly carried envelope data wrapper: %s", rec.Body.String())
		}
		if report.Schema == "" || !report.Supported || len(report.Sections) == 0 || len(report.Truth) == 0 {
			t.Fatalf("unexpected plain report shape: %+v; body=%s", report, rec.Body.String())
		}
	})

	t.Run("200_envelope_json", func(t *testing.T) {
		t.Parallel()
		rec := serveComposeMux(t, mux, http.MethodPost, serviceReportComposeRoute, validWithSupplyChain, eshuEnvelopeMIME)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; want 200; body=%s", rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
			t.Fatalf("Content-Type = %q; want application/json; charset=utf-8", ct)
		}
		var env struct {
			Data *struct {
				Schema    string `json:"schema"`
				Supported bool   `json:"supported"`
				Sections  []any  `json:"sections"`
			} `json:"data"`
			Truth map[string]any `json:"truth"`
			Error any            `json:"error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode envelope report: %v; body=%s", err, rec.Body.String())
		}
		if env.Error != nil || env.Data == nil || len(env.Truth) == 0 {
			t.Fatalf("unexpected envelope response: %+v; body=%s", env, rec.Body.String())
		}
		if env.Data.Schema == "" || !env.Data.Supported || len(env.Data.Sections) == 0 {
			t.Fatalf("unexpected envelope report data: %+v; body=%s", env.Data, rec.Body.String())
		}
	})

	errorCases := []struct {
		name       string
		body       []byte
		accept     string
		wantStatus int
		wantDetail string
	}{
		{
			name:       "missing_dossier_empty_object_plain",
			body:       []byte(`{}`),
			wantStatus: http.StatusBadRequest,
			wantDetail: "dossier is required",
		},
		{
			name:       "missing_dossier_empty_object_envelope",
			body:       []byte(`{}`),
			accept:     eshuEnvelopeMIME,
			wantStatus: http.StatusBadRequest,
			wantDetail: "dossier is required",
		},
		{
			name:       "missing_dossier_null_envelope",
			body:       []byte(`{"dossier":null}`),
			accept:     eshuEnvelopeMIME,
			wantStatus: http.StatusBadRequest,
			wantDetail: "dossier is required",
		},
		{
			name:       "unknown_field_plain",
			body:       []byte(`{"dossier":{"service":{"name":"checkout","id":"svc-1"}},"unknown_field":1}`),
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "unknown_field_envelope",
			body:       []byte(`{"dossier":{"service":{"name":"checkout","id":"svc-1"}},"unknown_field":1}`),
			accept:     eshuEnvelopeMIME,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "trailing_json_envelope",
			body:       append(append([]byte(nil), validBody...), " {}"...),
			accept:     eshuEnvelopeMIME,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "oversize_body_plain",
			body:       oversizeRaw,
			wantStatus: http.StatusRequestEntityTooLarge,
		},
		{
			name:       "oversize_body_envelope",
			body:       oversizeRaw,
			accept:     eshuEnvelopeMIME,
			wantStatus: http.StatusRequestEntityTooLarge,
		},
	}

	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := serveComposeMux(t, mux, http.MethodPost, serviceReportComposeRoute, tc.body, tc.accept)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d; want %d; body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.accept == eshuEnvelopeMIME {
				var env struct {
					Data  any `json:"data"`
					Error *struct {
						Code    string `json:"code"`
						Message string `json:"message"`
					} `json:"error"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
					t.Fatalf("decode error envelope: %v; body=%s", err, rec.Body.String())
				}
				if env.Data != nil || env.Error == nil || env.Error.Code != "invalid_argument" {
					t.Fatalf("unexpected error envelope: %+v; body=%s", env, rec.Body.String())
				}
				if tc.wantDetail != "" && env.Error.Message != tc.wantDetail {
					t.Fatalf("error.message = %q; want %q", env.Error.Message, tc.wantDetail)
				}
				return
			}
			var plain struct {
				Error  string `json:"error"`
				Detail string `json:"detail"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &plain); err != nil {
				t.Fatalf("decode plain error: %v; body=%s", err, rec.Body.String())
			}
			if plain.Error == "" || plain.Detail == "" {
				t.Fatalf("unexpected plain error shape: %+v; body=%s", plain, rec.Body.String())
			}
			if tc.wantDetail != "" && plain.Detail != tc.wantDetail {
				t.Fatalf("detail = %q; want %q", plain.Detail, tc.wantDetail)
			}
		})
	}
}
