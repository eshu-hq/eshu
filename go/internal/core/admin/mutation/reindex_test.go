// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
	"github.com/eshu-hq/eshu/go/internal/query"
)

const reindexRoute = "/api/v0/admin/reindex"

func TestMountReindexRejectsNilMux(t *testing.T) {
	t.Parallel()
	if err := mutation.MountReindex(nil, mutation.Deps{}); err == nil {
		t.Fatal("MountReindex(nil, ...) returned nil error")
	}
}

// TestMountReindexGuardAndNilStore: over a nil DB the two reindex scopes
// answer their own 503, the fleet port's and the repository ports'.
func TestMountReindexGuardAndNilStore(t *testing.T) {
	t.Parallel()
	t.Run("workspace", func(t *testing.T) {
		t.Parallel()
		requireGuardAndNilStore(t, mutation.MountReindex, reindexRoute, `{}`, "reindex handler not configured")
	})
	t.Run("repository", func(t *testing.T) {
		t.Parallel()
		requireGuardAndNilStore(t, mutation.MountReindex, reindexRoute,
			`{"scope":"repository","repositories":["r"]}`, "repository reindex handler not configured")
	})
}

// TestMountReindexDecodesBeforeThePortCheck: core decodes the body before it
// checks a port, so a bad body over a nil DB is a 400, not the 503.
func TestMountReindexDecodesBeforeThePortCheck(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	if err := mutation.MountReindex(mux, mutation.Deps{}); err != nil {
		t.Fatalf("mount: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, reindexRoute, strings.NewReader(`{"force":false}`))
	req = req.WithContext(query.ContextWithSharedAuthContext(req.Context()))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d (%s), want 400", rec.Code, rec.Body.String())
	}
}
