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
	packetRenderRoute        = "/api/v0/investigation/packet/render"
	maxPacketRenderBodyBytes = 1 << 20
)

func servePacketRenderMux(
	t *testing.T,
	mux http.Handler,
	method, target string,
	body []byte,
) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func mountPacketRenderMux(t *testing.T) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := coreserve.MountInvestigationPacketRender(mux); err != nil {
		t.Fatalf("MountInvestigationPacketRender(mux) = %v; want nil", err)
	}
	return mux
}

func samplePacketRenderPayload(t *testing.T, format string) []byte {
	t.Helper()
	payload := map[string]any{
		"packet": map[string]any{
			"schema":    "eshu.investigation_evidence_packet.v1",
			"packet_id": "pkt-coreserve-1",
			"identity": map[string]any{
				"family":  "supply_chain_impact",
				"subject": map[string]string{"finding_id": "F-1"},
				"basis":   "deterministic",
			},
			"truth": map[string]any{
				"level": "exact",
				"basis": "authoritative_graph",
				"freshness": map[string]any{
					"state": "fresh",
				},
			},
		},
	}
	if format != "" {
		payload["format"] = format
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal packet render payload: %v", err)
	}
	return raw
}

func TestMountInvestigationPacketRenderNilMux(t *testing.T) {
	t.Parallel()
	if err := coreserve.MountInvestigationPacketRender(nil); err == nil {
		t.Fatal("MountInvestigationPacketRender(nil) = nil; want non-nil error")
	}
}

func TestMountInvestigationPacketRenderTwicePanics(t *testing.T) {
	t.Parallel()
	mux := mountPacketRenderMux(t)
	defer func() {
		if recover() == nil {
			t.Fatal("second MountInvestigationPacketRender(mux) did not panic")
		}
	}()
	_ = coreserve.MountInvestigationPacketRender(mux)
}

func TestMountInvestigationPacketRenderRouteAndMethodIsolation(t *testing.T) {
	t.Parallel()
	mux := mountPacketRenderMux(t)

	getRec := servePacketRenderMux(t, mux, http.MethodGet, packetRenderRoute, nil)
	if getRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET %s = %d; want 405", packetRenderRoute, getRec.Code)
	}

	unmounted := []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/v0/service/report/compose"},
		{http.MethodGet, "/readyz"},
		{http.MethodGet, "/api/v0/surface-inventory"},
		{http.MethodGet, "/api/v0/metrics/timeseries"},
	}
	for _, tc := range unmounted {
		rec := servePacketRenderMux(t, mux, tc.method, tc.path, nil)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s %s = %d; want 404 (must stay unmounted)", tc.method, tc.path, rec.Code)
		}
	}
}

func TestMountInvestigationPacketRenderFormatsAndErrors(t *testing.T) {
	t.Parallel()
	mux := mountPacketRenderMux(t)

	formatCases := []struct {
		name        string
		format      string
		wantCT      string
		wantContain string
	}{
		{"default json", "", "application/json", "pkt-coreserve-1"},
		{"explicit json", "json", "application/json", "pkt-coreserve-1"},
		{"markdown", "markdown", "text/markdown", "pkt-coreserve-1"},
		{"html", "html", "text/html", "pkt-coreserve-1"},
	}
	for _, tc := range formatCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := servePacketRenderMux(t, mux, http.MethodPost, packetRenderRoute, samplePacketRenderPayload(t, tc.format))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d; want 200; body=%s", rec.Code, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, tc.wantCT) {
				t.Errorf("Content-Type = %q; want prefix %q", ct, tc.wantCT)
			}
			if !strings.Contains(rec.Body.String(), tc.wantContain) {
				t.Errorf("body %q does not contain %q", rec.Body.String(), tc.wantContain)
			}
		})
	}

	errCases := []struct {
		name     string
		body     []byte
		wantCode int
	}{
		{"missing packet_id", []byte(`{"packet":{"schema":"eshu.investigation_evidence_packet.v1"}}`), http.StatusBadRequest},
		{"unknown field", []byte(`{"packet":{"packet_id":"p1"},"extra":true}`), http.StatusBadRequest},
		{"trailing json", []byte(`{"packet":{"packet_id":"p1"}}{}`), http.StatusBadRequest},
		{"unsupported format", samplePacketRenderPayload(t, "yaml"), http.StatusBadRequest},
		{"oversize body", []byte(`{"packet":{"packet_id":"` + strings.Repeat("a", maxPacketRenderBodyBytes+16) + `"}}`), http.StatusRequestEntityTooLarge},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := servePacketRenderMux(t, mux, http.MethodPost, packetRenderRoute, tc.body)
			if rec.Code != tc.wantCode {
				t.Fatalf("status = %d; want %d; body=%s", rec.Code, tc.wantCode, rec.Body.String())
			}
		})
	}
}
