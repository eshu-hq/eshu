// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/coreserve"
)

// codeFlowTrioMounts is the three remaining code-flow route mounts
// (eshu-hq/eshu-api#384, #385, #386) with the path each must own.
var codeFlowTrioMounts = []struct {
	name  string
	path  string
	mount func(*http.ServeMux, coreserve.CodeFlowDeps) error
}{
	{"pdg-summary", "/api/v0/code/flow/pdg-summary", coreserve.MountCodeFlowPdgSummary},
	{"reaching-def", "/api/v0/code/flow/reaching-def", coreserve.MountCodeFlowReachingDef},
	{"taint-path", "/api/v0/code/flow/taint-path", coreserve.MountCodeFlowTaintPath},
}

// postCodeFlowRoute posts body to path with no auth context, mirroring
// the cfg-summary smoke helper: the routes carry no guard.
func postCodeFlowRoute(t *testing.T, mux http.Handler, path, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

// TestMountCodeFlowTrioNilMux proves a nil mux is a mount error for
// each trio mount, mirroring the cfg-summary nil-mux contract through
// the exported surface only.
func TestMountCodeFlowTrioNilMux(t *testing.T) {
	for _, tc := range codeFlowTrioMounts {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.mount(nil, coreserve.CodeFlowDeps{}); err == nil {
				t.Fatal("mount(nil, _) = nil; want a non-nil error")
			}
		})
	}
}

// TestCodeFlowTrioMountNilReaderServes503 proves each trio mount with
// no reader keeps the staying fail-closed 503 from handleCodeFlow:
// a host that has not wired a pool answers "code-flow store is
// unavailable", never a backend leak.
func TestCodeFlowTrioMountNilReaderServes503(t *testing.T) {
	for _, tc := range codeFlowTrioMounts {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			if err := tc.mount(mux, coreserve.CodeFlowDeps{}); err != nil {
				t.Fatalf("mount: %v", err)
			}
			code, body := postCodeFlowRoute(t, mux, tc.path, codeFlowSmokeBody)
			if code != http.StatusServiceUnavailable {
				t.Fatalf("nil-reader status = %d; want 503; body = %s", code, body)
			}
			if !strings.Contains(body, "code-flow store is unavailable") {
				t.Errorf("nil-reader body = %s; want the fixed %q", body, "code-flow store is unavailable")
			}
		})
	}
}

// TestCodeFlowTrioMountReaderThreadedServesStoreError proves the
// reader built by NewCodeFlowReader is the store each trio mount
// serves, exactly as for cfg-summary: a store whose backend fails
// answers the fixed 500, not the nil-store 503. The fake connector
// fails every dial, so no database is needed.
func TestCodeFlowTrioMountReaderThreadedServesStoreError(t *testing.T) {
	for _, tc := range codeFlowTrioMounts {
		t.Run(tc.name, func(t *testing.T) {
			db := sql.OpenDB(&fakeConnector{dialErr: leakError{}})
			t.Cleanup(func() { _ = db.Close() })
			mux := http.NewServeMux()
			deps := coreserve.CodeFlowDeps{CodeFlow: coreserve.NewCodeFlowReader(db)}
			if err := tc.mount(mux, deps); err != nil {
				t.Fatalf("mount: %v", err)
			}
			code, body := postCodeFlowRoute(t, mux, tc.path, codeFlowSmokeBody)
			if code != http.StatusInternalServerError {
				t.Fatalf("broken-store status = %d; want 500; body = %s", code, body)
			}
			if !strings.Contains(body, "code-flow read failed") {
				t.Errorf("broken-store body = %s; want the fixed %q", body, "code-flow read failed")
			}
			if strings.Contains(body, "code-flow store is unavailable") {
				t.Errorf("broken-store body = %s; the reader must be threaded, not the nil-store path", body)
			}
		})
	}
}

// TestCodeFlowTrioMountsOwnOnlyTheirRoute proves each trio mount
// registers exactly its own route: the sibling flow routes stay 404
// on a mux carrying only one mount.
func TestCodeFlowTrioMountsOwnOnlyTheirRoute(t *testing.T) {
	siblings := []string{
		"/api/v0/code/flow/cfg-summary",
		"/api/v0/code/flow/pdg-summary",
		"/api/v0/code/flow/reaching-def",
		"/api/v0/code/flow/taint-path",
	}
	for _, tc := range codeFlowTrioMounts {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			if err := tc.mount(mux, coreserve.CodeFlowDeps{}); err != nil {
				t.Fatalf("mount: %v", err)
			}
			for _, path := range siblings {
				code, _ := postCodeFlowRoute(t, mux, path, codeFlowSmokeBody)
				if path == tc.path {
					if code == http.StatusNotFound {
						t.Errorf("own route %s = 404; want the mounted handler", path)
					}
					continue
				}
				if code != http.StatusNotFound {
					t.Errorf("sibling route %s = %d; want 404", path, code)
				}
			}
		})
	}
}
