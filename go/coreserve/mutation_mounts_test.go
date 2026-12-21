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

	refinalizeRoute           = "/api/v0/admin/refinalize"
	recoverGenerationsRoute   = "/api/v0/admin/recover-generations"
	backfillRoute             = "/api/v0/admin/backfill"
	deadLetterRoute           = "/api/v0/admin/dead-letter"
	skipRoute                 = "/api/v0/admin/skip"
	reindexRoute              = "/api/v0/admin/reindex"
	retirementsRoute          = "/api/v0/admin/repository-retirements"
	scopeRetirementsRoute     = "/api/v0/admin/scope-retirements"
	nvdBaselineTripCloseRoute = "/api/v0/admin/nvd-baseline-trip/close"
)

// adminMount is one admin mutation mount other than the #336 retire mount,
// which mutation_test.go drives on its own, with a body that passes core's
// validation and reaches the mount's nil-store answer.
type adminMount struct {
	name       string
	mount      func(*http.ServeMux, coreserve.AdminMutationDeps) error
	route      string
	body       string
	nilMuxErr  string
	nilDBError string
}

func adminMounts() []adminMount {
	return []adminMount{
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
		{
			name:       "refinalize",
			mount:      coreserve.MountAdminRefinalize,
			route:      refinalizeRoute,
			body:       `{"scope_ids":["s"]}`,
			nilMuxErr:  "mount refinalize: nil mux",
			nilDBError: "recovery handler not configured",
		},
		{
			name:       "recover_generations",
			mount:      coreserve.MountAdminRecoverGenerations,
			route:      recoverGenerationsRoute,
			body:       `{"scope_ids":["s"],"reason":"r","idempotency_key":"k"}`,
			nilMuxErr:  "mount recover-generations: nil mux",
			nilDBError: "recovery handler not configured",
		},
		{
			name:       "backfill",
			mount:      coreserve.MountAdminBackfill,
			route:      backfillRoute,
			body:       `{"scope_id":"s","generation_id":"g","operator_note":"n"}`,
			nilMuxErr:  "mount backfill: nil mux",
			nilDBError: "admin store not configured",
		},
		{
			name:       "dead_letter",
			mount:      coreserve.MountAdminDeadLetter,
			route:      deadLetterRoute,
			body:       `{"work_item_ids":["w"],"stage":"reducer","limit":10,"operator_note":"n"}`,
			nilMuxErr:  "mount dead-letter: nil mux",
			nilDBError: "admin store not configured",
		},
		{
			name:       "skip",
			mount:      coreserve.MountAdminSkip,
			route:      skipRoute,
			body:       `{"repository_id":"s","operator_note":"n"}`,
			nilMuxErr:  "mount skip: nil mux",
			nilDBError: "admin store not configured",
		},
		{
			name:       "reindex",
			mount:      coreserve.MountAdminReindex,
			route:      reindexRoute,
			body:       `{}`,
			nilMuxErr:  "mount reindex: nil mux",
			nilDBError: "reindex handler not configured",
		},
		{
			name:       "repository_retirements",
			mount:      coreserve.MountAdminRepositoryRetirements,
			route:      retirementsRoute,
			body:       `{"repositories":["r"],"reason":"r","idempotency_key":"k"}`,
			nilMuxErr:  "mount repository retirements: nil mux",
			nilDBError: "repository retirement handler not configured",
		},
		{
			name:       "scope_retirements",
			mount:      coreserve.MountAdminScopeRetirements,
			route:      scopeRetirementsRoute,
			body:       `{"scope_ids":["s"],"reason":"r","idempotency_key":"k","dry_run":false,"confirm_scope_ids":["s"]}`,
			nilMuxErr:  "mount scope retirements: nil mux",
			nilDBError: "scope retirement handler not configured",
		},
		{
			name:       "nvd_baseline_trip_close",
			mount:      coreserve.MountAdminNVDBaselineTripClose,
			route:      nvdBaselineTripCloseRoute,
			body:       `{"baseline_run_id":"run-1","reason":"six quiet hours confirmed","actor":"oncall-alice"}`,
			nilMuxErr:  "mount nvd baseline trip close: nil mux",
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

// TestAdminMutationMountsRefuseNilMux pairs each nil-mux refusal, which carries
// core's own error text, with a successful mount on a real mux.
func TestAdminMutationMountsRefuseNilMux(t *testing.T) {
	for _, m := range adminMounts() {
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

// TestAdminMutationMountsGuardMatrix drives each mounted route with no database,
// the way a host that has not wired its pool would. The guard answers before
// the store: a request without an auth context is a host configuration
// fault, and a shared principal reaches core's nil-store answer.
func TestAdminMutationMountsGuardMatrix(t *testing.T) {
	for _, m := range adminMounts() {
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

// TestAdminMutationMountsTwicePanics records that each mount registers core's own
// pattern on the caller's mux: a second mount of one route collides.
func TestAdminMutationMountsTwicePanics(t *testing.T) {
	for _, m := range adminMounts() {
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

// TestAllAdminMutationMountsShareOneMux proves every exported mount uses a
// distinct pattern: a host can serve every operation from one mux, and the
// mounted routes match the registry paths.
func TestAllAdminMutationMountsShareOneMux(t *testing.T) {
	mux := http.NewServeMux()
	mounts := map[coreserve.AdminMutationOperationID]func(*http.ServeMux, coreserve.AdminMutationDeps) error{
		coreserve.AdminMutationWorkflowRetireUnclaimed:      coreserve.MountAdminWorkflowRetireUnclaimed,
		coreserve.AdminMutationCollectorFailuresAcknowledge: coreserve.MountAdminCollectorFailuresAcknowledge,
		coreserve.AdminMutationReplay:                       coreserve.MountAdminReplay,
		coreserve.AdminMutationReopen:                       coreserve.MountAdminReopen,
		coreserve.AdminMutationRefinalize:                   coreserve.MountAdminRefinalize,
		coreserve.AdminMutationRecoverGenerations:           coreserve.MountAdminRecoverGenerations,
		coreserve.AdminMutationBackfill:                     coreserve.MountAdminBackfill,
		coreserve.AdminMutationDeadLetter:                   coreserve.MountAdminDeadLetter,
		coreserve.AdminMutationSkip:                         coreserve.MountAdminSkip,
		coreserve.AdminMutationReindex:                      coreserve.MountAdminReindex,
		coreserve.AdminMutationRepositoryRetirements:        coreserve.MountAdminRepositoryRetirements,
		coreserve.AdminMutationScopeRetirements:             coreserve.MountAdminScopeRetirements,
		coreserve.AdminMutationNVDBaselineTripClose:         coreserve.MountAdminNVDBaselineTripClose,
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

// TestAdminMutationMountsValidateBeforeStore records the nil-DB answers that
// depend on the body: refinalize and reindex validate the body before they
// reach the store, and a repository reindex has its own nil-store answer. A
// valid body for each reaches the store, as TestAdminMutationMountsGuardMatrix
// shows.
func TestAdminMutationMountsValidateBeforeStore(t *testing.T) {
	mux := http.NewServeMux()
	if err := coreserve.MountAdminRefinalize(mux, coreserve.AdminMutationDeps{}); err != nil {
		t.Fatalf("mount refinalize: %v", err)
	}
	if err := coreserve.MountAdminReindex(mux, coreserve.AdminMutationDeps{}); err != nil {
		t.Fatalf("mount reindex: %v", err)
	}
	cases := []struct {
		name       string
		route      string
		body       string
		wantCode   int
		wantDetail string
	}{
		{"refinalize without scope_ids", refinalizeRoute, `{}`, http.StatusBadRequest, "scope_ids is required and must not be empty"},
		{"reindex with an unknown field", reindexRoute, `{"no_such_field":1}`, http.StatusBadRequest, ""},
		{"repository reindex without a database", reindexRoute, `{"scope":"repository","repositories":["r"]}`, http.StatusServiceUnavailable, "repository reindex handler not configured"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, detail := serveMounted(t, mux, http.MethodPost, tc.route, tc.body, true)
			if code != tc.wantCode {
				t.Fatalf("status = %d (detail %q); want %d", code, detail, tc.wantCode)
			}
			if tc.wantDetail != "" && detail != tc.wantDetail {
				t.Fatalf("detail = %q; want %q", detail, tc.wantDetail)
			}
		})
	}
}
