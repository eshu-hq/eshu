// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCloudInventoryHandlerCloudflareProviderAndAccountIDReadback(t *testing.T) {
	t.Parallel()

	scopeID := "cloudflare:cf-acct-1:global"
	db, recorder := openRecordingContentReaderDB(t, []recordingContentReaderQueryResult{
		{columns: []string{"payload"}, rows: [][]driver.Value{
			{cloudInventoryAccountAliasPayloadRow(t, "cloudflare", scopeID, "cloudflare:cf-acct-1:global:cloudflare_zone:zone-1", "cf-acct-1")},
		}},
	})
	handler := &CloudInventoryHandler{Content: NewContentReader(db), Profile: ProfileProduction}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/inventory?provider=cloudflare&account_id=cf-acct-1", nil)
	req.Header.Set("Accept", EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	if got, want := len(recorder.queries), 1; got != want {
		t.Fatalf("Postgres received %d queries, want exactly %d", got, want)
	}
	dispatched := recorder.queries[0]
	if !strings.Contains(dispatched, "fact_records.payload->>'account_id' = $") {
		t.Fatalf("dispatched query missing account-alias predicate:\n%s", dispatched)
	}
	if !strings.Contains(dispatched, "fact_records.payload->>'provider' = $") {
		t.Fatalf("dispatched query missing provider predicate:\n%s", dispatched)
	}
	foundAccount := false
	for _, arg := range recorder.args[0] {
		if fmt.Sprintf("%v", arg) == "cf-acct-1" {
			foundAccount = true
		}
	}
	if !foundAccount {
		t.Fatalf("bound args %#v did not include cf-acct-1", recorder.args[0])
	}

	var resp ResponseEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("json.Unmarshal() error = %v, want nil", err)
	}
	data := resp.Data.(map[string]any)
	scope := data["scope"].(map[string]any)
	if got, want := scope["account_id"], "cf-acct-1"; got != want {
		t.Fatalf(`scope["account_id"] = %#v, want %#v`, got, want)
	}
}
