// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"net/http"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
)

// Symbol-search mount byte-parity tests (eshu-hq/eshu-api#396), split from
// code_search_mount_test.go for the file-size cap; shared fixtures live
// there.

// TestMountCodeSymbolSearchMatchesDirectMountByteParity proves the symbol
// seam is byte-identical to the direct mount on every wire shape.
func TestMountCodeSymbolSearchMatchesDirectMountByteParity(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		body    string
		accept  string
		store   func() ContentStore
		wantNil bool
	}{
		{
			name: "success/envelope", body: symbolSearchMountBody, accept: querycontract.EnvelopeMIMEType,
			store: func() ContentStore { return content.FakePortContentStore{Entities: searchMountEntities()} },
		},
		{
			name: "missing-symbol/envelope", body: `{"repo_id":"repo-a"}`, accept: querycontract.EnvelopeMIMEType,
			store: func() ContentStore { return content.FakePortContentStore{Entities: searchMountEntities()} },
		},
		{name: "nil-store/envelope", body: symbolSearchMountBody, accept: querycontract.EnvelopeMIMEType, wantNil: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var wantStore, gotStore ContentStore
			var wantGraph, gotGraph GraphQuery
			if !tc.wantNil {
				wantStore = tc.store()
				gotStore = tc.store()
				wantGraph = emptySearchGraphReader()
				gotGraph = emptySearchGraphReader()
			}

			wantMux := http.NewServeMux()
			(&CodeHandler{Neo4j: wantGraph, Content: wantStore, Profile: ProfileLocalAuthoritative}).Mount(wantMux)
			want := serveMountedSearchRequest(t, wantMux, "/api/v0/code/symbols/search", tc.body, tc.accept)

			gotMux := mountSymbolSearchOnly(t, CodeSearchDeps{Neo4j: gotGraph, Content: gotStore, Profile: ProfileLocalAuthoritative})
			got := serveMountedSearchRequest(t, gotMux, "/api/v0/code/symbols/search", tc.body, tc.accept)

			if want.Code != got.Code {
				t.Fatalf("status differs: direct = %d, seam = %d; seam body = %s", want.Code, got.Code, got.Body.String())
			}
			if want.Body.String() != got.Body.String() {
				t.Errorf("body differs:\n direct %s\n seam   %s", want.Body.String(), got.Body.String())
			}

			switch tc.name {
			case "success/envelope":
				if got.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200; body = %s", got.Code, got.Body.String())
				}
				if body := searchMountData(t, got); body["source_backend"] != symbolSourceBackendNameFallback {
					t.Errorf("source_backend = %v, want %q (plain fake answers the name fallback)", body["source_backend"], symbolSourceBackendNameFallback)
				}
			case "missing-symbol/envelope":
				if got.Code != http.StatusBadRequest {
					t.Fatalf("status = %d, want 400; body = %s", got.Code, got.Body.String())
				}
			case "nil-store/envelope":
				if got.Code != http.StatusServiceUnavailable {
					t.Fatalf("status = %d, want 503; body = %s", got.Code, got.Body.String())
				}
			}
		})
	}
}
