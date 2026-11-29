// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/coreserve"
)

const (
	acknowledgeRoute = "/api/v0/admin/collector-failures/acknowledge"
	replayRoute      = "/api/v0/admin/replay"
	reopenRoute      = "/api/v0/admin/reopen"
)

// ledgerMount is one of the three ledger-backed admin mutation mounts that
// v0.3.0 adds next to the #336 retire mount.
type ledgerMount struct {
	name       string
	mount      func(*http.ServeMux, coreserve.AdminMutationDeps) error
	route      string
	body       string
	nilMuxErr  string
	nilDBError string
}

func ledgerMounts() []ledgerMount {
	return []ledgerMount{
		{
			name:       "acknowledge",
			mount:      coreserve.MountAdminCollectorFailuresAcknowledge,
			route:      acknowledgeRoute,
			body:       `{"collector_kind":"git","instance_id":"x","scope_id":"s","reason":"r","idempotency_key":"k"}`,
			nilMuxErr:  "mount collector failures acknowledge: nil mux",
			nilDBError: "collector terminal failure acknowledgement is not configured",
		},
		{
			name:       "replay",
			mount:      coreserve.MountAdminReplay,
			route:      replayRoute,
			body:       `{"scope_id":"s","reason":"r","idempotency_key":"k"}`,
			nilMuxErr:  "mount replay: nil mux",
			nilDBError: "admin store not configured",
		},
		{
			name:       "reopen",
			mount:      coreserve.MountAdminReopen,
			route:      reopenRoute,
			body:       `{"domain":"workload_materialization","scope_id":"s","reason":"r","idempotency_key":"k"}`,
			nilMuxErr:  "mount reopen: nil mux",
			nilDBError: "admin store not configured",
		},
	}
}

// serveMounted sends one request to route on mux and returns the status and
// the error detail, if the body carries one.
func serveMounted(t *testing.T, mux http.Handler, method, route, body string, shared bool) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, route, strings.NewReader(body))
	if shared {
		req = req.WithContext(coreserve.ContextWithSharedAuthContext(req.Context()))
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var payload struct {
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &payload)
	return rec.Code, payload.Detail
}

// TestLedgerMountsRefuseNilMux pairs each nil-mux refusal, which carries
// core's own error text, with a successful mount on a real mux.
func TestLedgerMountsRefuseNilMux(t *testing.T) {
	for _, m := range ledgerMounts() {
		t.Run(m.name, func(t *testing.T) {
			err := m.mount(nil, coreserve.AdminMutationDeps{})
			if err == nil || err.Error() != m.nilMuxErr {
				t.Fatalf("mount(nil mux) = %v; want %q", err, m.nilMuxErr)
			}
			mux := http.NewServeMux()
			if err := m.mount(mux, coreserve.AdminMutationDeps{}); err != nil {
				t.Fatalf("mount(real mux) = %v; want nil", err)
			}
			if _, pattern := mux.Handler(httptest.NewRequest(http.MethodPost, m.route, nil)); pattern != "POST "+m.route {
				t.Fatalf("pattern = %q; want POST %s", pattern, m.route)
			}
		})
	}
}

// TestLedgerMountsGuardMatrix drives each mounted route with no database,
// the way a host that has not wired its pool would. The guard answers before
// the store: a request without an auth context is a host configuration
// fault, and a shared principal reaches core's nil-store answer.
func TestLedgerMountsGuardMatrix(t *testing.T) {
	for _, m := range ledgerMounts() {
		mux := http.NewServeMux()
		if err := m.mount(mux, coreserve.AdminMutationDeps{}); err != nil {
			t.Fatalf("%s mount: %v", m.name, err)
		}
		cases := []struct {
			name       string
			method     string
			shared     bool
			wantCode   int
			wantDetail string
		}{
			{"no auth context", http.MethodPost, false, http.StatusServiceUnavailable, "admin mutation authorization context is not configured"},
			{"shared principal without a database", http.MethodPost, true, http.StatusServiceUnavailable, m.nilDBError},
			{"wrong method", http.MethodGet, true, http.StatusMethodNotAllowed, ""},
		}
		for _, tc := range cases {
			t.Run(m.name+"/"+tc.name, func(t *testing.T) {
				code, detail := serveMounted(t, mux, tc.method, m.route, m.body, tc.shared)
				if code != tc.wantCode {
					t.Fatalf("status = %d; want %d", code, tc.wantCode)
				}
				if tc.wantDetail != "" && detail != tc.wantDetail {
					t.Fatalf("detail = %q; want %q", detail, tc.wantDetail)
				}
			})
		}
	}
}

// TestLedgerMountsTwicePanics records that each mount registers core's own
// pattern on the caller's mux: a second mount of one route collides.
func TestLedgerMountsTwicePanics(t *testing.T) {
	for _, m := range ledgerMounts() {
		t.Run(m.name, func(t *testing.T) {
			mux := http.NewServeMux()
			if err := m.mount(mux, coreserve.AdminMutationDeps{}); err != nil {
				t.Fatalf("first mount: %v", err)
			}
			defer func() {
				if recover() == nil {
					t.Fatal("second mount on one mux did not panic")
				}
			}()
			_ = m.mount(mux, coreserve.AdminMutationDeps{})
		})
	}
}

// TestAllAdminMutationMountsShareOneMux proves the four v0.3.0 mounts use
// distinct patterns: a host can serve every operation from one mux, and the
// mounted routes match the registry paths.
func TestAllAdminMutationMountsShareOneMux(t *testing.T) {
	mux := http.NewServeMux()
	mounts := map[coreserve.AdminMutationOperationID]func(*http.ServeMux, coreserve.AdminMutationDeps) error{
		coreserve.AdminMutationWorkflowRetireUnclaimed:      coreserve.MountAdminWorkflowRetireUnclaimed,
		coreserve.AdminMutationCollectorFailuresAcknowledge: coreserve.MountAdminCollectorFailuresAcknowledge,
		coreserve.AdminMutationReplay:                       coreserve.MountAdminReplay,
		coreserve.AdminMutationReopen:                       coreserve.MountAdminReopen,
	}
	ops := coreserve.AdminMutationOperations()
	if len(ops) != len(mounts) {
		t.Fatalf("operations = %d; mounts = %d", len(ops), len(mounts))
	}
	for _, op := range ops {
		mount, ok := mounts[op.ID]
		if !ok {
			t.Fatalf("operation %q has no exported mount", op.ID)
		}
		if err := mount(mux, coreserve.AdminMutationDeps{}); err != nil {
			t.Fatalf("mount %s: %v", op.ID, err)
		}
	}
	for _, op := range ops {
		if _, pattern := mux.Handler(httptest.NewRequest(op.Method, op.Path, nil)); pattern != op.Method+" "+op.Path {
			t.Errorf("%s pattern = %q; want %s %s", op.ID, pattern, op.Method, op.Path)
		}
	}
}
