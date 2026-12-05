// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package support

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func serveMountedMuxRequest(
	t *testing.T,
	mux *http.ServeMux,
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

func mountServiceReportComposeOnly(t *testing.T) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := MountServiceReportCompose(mux); err != nil {
		t.Fatalf("MountServiceReportCompose() error = %v", err)
	}
	return mux
}

func TestMountServiceReportComposeNilMux(t *testing.T) {
	t.Parallel()
	if err := MountServiceReportCompose(nil); err == nil {
		t.Fatal("MountServiceReportCompose(nil) error = nil, want non-nil")
	}
}

func TestMountServiceReportComposeMatchesDirectMountByteParity(t *testing.T) {
	t.Parallel()

	dossier, truth := sampleDossier()
	validBody := mustJSON(t, ComposeRequest{Dossier: dossier, Truth: truth})

	supplyChain := map[string]any{"inventory": []any{"pkg-a"}}
	validWithSupplyChainBody := mustJSON(t, ComposeRequest{
		Dossier:          dossier,
		Truth:            truth,
		SupplyChain:      supplyChain,
		SupplyChainTruth: truth,
	})

	oversizeDossier, _ := sampleDossier()
	oversizeDossier["pad"] = strings.Repeat("z", maxComposeBodyBytes+1)
	oversizeBody := mustJSON(t, ComposeRequest{Dossier: oversizeDossier})

	cases := []struct {
		name       string
		body       []byte
		accept     string
		wantStatus int
	}{
		{
			name:       "valid/plain",
			body:       validBody,
			wantStatus: http.StatusOK,
		},
		{
			name:       "valid/envelope",
			body:       validBody,
			accept:     querycontract.EnvelopeMIMEType,
			wantStatus: http.StatusOK,
		},
		{
			name:       "valid_with_supply_chain/plain",
			body:       validWithSupplyChainBody,
			wantStatus: http.StatusOK,
		},
		{
			name:       "valid_with_supply_chain/envelope",
			body:       validWithSupplyChainBody,
			accept:     querycontract.EnvelopeMIMEType,
			wantStatus: http.StatusOK,
		},
		{
			name:       "missing_dossier_empty_object/plain",
			body:       []byte(`{}`),
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "missing_dossier_empty_object/envelope",
			body:       []byte(`{}`),
			accept:     querycontract.EnvelopeMIMEType,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "missing_dossier_null/envelope",
			body:       []byte(`{"dossier":null}`),
			accept:     querycontract.EnvelopeMIMEType,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "missing_dossier_nil_body/envelope",
			body:       nil,
			accept:     querycontract.EnvelopeMIMEType,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "unknown_field/plain",
			body:       withUnknownField(t, validBody),
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "unknown_field/envelope",
			body:       withUnknownField(t, validBody),
			accept:     querycontract.EnvelopeMIMEType,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "trailing_json/plain",
			body:       withTrailingValue(t, ComposeRequest{Dossier: dossier, Truth: truth}),
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "trailing_json/envelope",
			body:       withTrailingValue(t, ComposeRequest{Dossier: dossier, Truth: truth}),
			accept:     querycontract.EnvelopeMIMEType,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "oversize_body/plain",
			body:       oversizeBody,
			wantStatus: http.StatusRequestEntityTooLarge,
		},
		{
			name:       "oversize_body/envelope",
			body:       oversizeBody,
			accept:     querycontract.EnvelopeMIMEType,
			wantStatus: http.StatusRequestEntityTooLarge,
		},
	}

	gotMux := mountServiceReportComposeOnly(t)
	refMux := http.NewServeMux()
	(&Handlers{}).Mount(refMux)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := serveMountedMuxRequest(t, gotMux, http.MethodPost, "/api/v0/service/report/compose", tc.body, tc.accept)
			ref := serveMountedMuxRequest(t, refMux, http.MethodPost, "/api/v0/service/report/compose", tc.body, tc.accept)

			if got.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", got.Code, tc.wantStatus, got.Body.String())
			}
			if got.Code != ref.Code {
				t.Fatalf("status mismatch: got %d, ref %d; got=%s ref=%s", got.Code, ref.Code, got.Body.String(), ref.Body.String())
			}
			if gotType, refType := got.Header().Get("Content-Type"), ref.Header().Get("Content-Type"); gotType != refType {
				t.Fatalf("Content-Type = %q, ref = %q", gotType, refType)
			}
			if !bytes.Equal(got.Body.Bytes(), ref.Body.Bytes()) {
				t.Fatalf("body differs from Handlers.Mount:\n got: %s\n ref: %s", got.Body.String(), ref.Body.String())
			}

			assertNegotiatedShape(t, got.Body.Bytes(), tc.wantStatus, tc.accept)
		})
	}
}

func assertNegotiatedShape(t *testing.T, body []byte, status int, accept string) {
	t.Helper()
	if accept == querycontract.EnvelopeMIMEType {
		var env querycontract.ResponseEnvelope
		if err := json.Unmarshal(body, &env); err != nil {
			t.Fatalf("decode envelope: %v; body=%s", err, body)
		}
		if status >= http.StatusBadRequest {
			if env.Error == nil || env.Error.Code != querycontract.ErrorCodeInvalidArgument {
				t.Fatalf("envelope error = %+v, want %q", env.Error, querycontract.ErrorCodeInvalidArgument)
			}
			return
		}
		if env.Data == nil || env.Error != nil {
			t.Fatalf("envelope = %+v, want non-nil Data and nil Error", env)
		}
		return
	}
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil {
		t.Fatalf("decode plain json: %v; body=%s", err, body)
	}
	if status >= http.StatusBadRequest {
		if _, ok := obj["error"]; !ok {
			t.Fatalf("plain error response missing 'error' key: %s", body)
		}
		if _, ok := obj["detail"]; !ok {
			t.Fatalf("plain error response missing 'detail' key: %s", body)
		}
	}
}

func TestMountServiceReportComposeMethodIsolation(t *testing.T) {
	t.Parallel()
	mux := mountServiceReportComposeOnly(t)

	getRec := serveMountedMuxRequest(t, mux, http.MethodGet, "/api/v0/service/report/compose", nil, querycontract.EnvelopeMIMEType)
	if getRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d, want 405; body=%s", getRec.Code, getRec.Body.String())
	}

	dossier, truth := sampleDossier()
	postRec := serveMountedMuxRequest(t, mux, http.MethodPost, "/api/v0/service/report/compose",
		mustJSON(t, ComposeRequest{Dossier: dossier, Truth: truth}), querycontract.EnvelopeMIMEType)
	if postRec.Code != http.StatusOK {
		t.Fatalf("POST status = %d, want 200; body=%s", postRec.Code, postRec.Body.String())
	}
}

func TestMountServiceReportComposeRouteIsolation(t *testing.T) {
	t.Parallel()
	gotMux := mountServiceReportComposeOnly(t)
	refMux := http.NewServeMux()
	(&Handlers{}).Mount(refMux)

	otherRoutes := []string{
		"/api/v0/investigation/packet/render",
		"/api/v0/report/bundle/capture",
		"/api/v0/report/bundle/validate",
		"/api/v0/answer-quality/score",
	}

	for _, path := range otherRoutes {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			got := serveMountedMuxRequest(t, gotMux, http.MethodPost, path, []byte(`{}`), querycontract.EnvelopeMIMEType)
			if got.Code != http.StatusNotFound {
				t.Fatalf("POST %s status = %d, want 404; body=%s", path, got.Code, got.Body.String())
			}
			// Positive control: Handlers.Mount does register each of these paths.
			ref := serveMountedMuxRequest(t, refMux, http.MethodPost, path, []byte(`{}`), querycontract.EnvelopeMIMEType)
			if ref.Code == http.StatusNotFound {
				t.Fatalf("reference Handlers.Mount returned 404 for %s; test route list is stale", path)
			}
		})
	}
}
