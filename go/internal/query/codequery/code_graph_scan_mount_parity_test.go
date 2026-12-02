// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// Graph-scan mount byte-parity tests (for eshu-hq/eshu-api#371, #375, #387,
// #389; Refs eshu#9669): each seam must be a pure routing seam — for every
// wire shape the seam body is byte-identical to a direct CodeHandler.Mount
// serving the same request.

// TestMountCodeBundlesMatchesDirectMountByteParity proves the bundles seam
// is a pure routing seam: for every wire shape (200 catalog page, 200
// plain, fixed-500 store error with no backend leak, unscoped 400 with no
// store call) the seam body is byte-identical to a direct CodeHandler.Mount
// serving the same request.
func TestMountCodeBundlesMatchesDirectMountByteParity(t *testing.T) {
	t.Parallel()

	storeErr := errors.New("bundles parity probe: backend exploded")
	cases := []struct {
		name     string
		profile  QueryProfile
		body     string
		accept   string
		anchor   []map[string]any
		counts   []map[string]any
		storeErr error
	}{
		{
			name: "success/envelope", profile: ProfileLocalAuthoritative,
			body: scanBundlesBody, accept: querycontract.EnvelopeMIMEType,
			anchor: scanBundlesAnchor(), counts: scanBundlesCounts(),
		},
		{
			name: "success/plain", profile: ProfileLocalAuthoritative,
			body:   scanBundlesBody,
			anchor: scanBundlesAnchor(), counts: scanBundlesCounts(),
		},
		{
			name: "store-error/envelope", profile: ProfileLocalAuthoritative,
			body: scanBundlesBody, accept: querycontract.EnvelopeMIMEType,
			storeErr: storeErr,
		},
		{
			name: "unscoped/envelope", profile: ProfileLocalAuthoritative,
			body: `{}`, accept: querycontract.EnvelopeMIMEType,
			anchor: scanBundlesAnchor(), counts: scanBundlesCounts(),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var wantCalls, gotCalls []bundlesCall
			wantFake := bundlesFake(tc.anchor, tc.counts, &wantCalls)
			gotFake := bundlesFake(tc.anchor, tc.counts, &gotCalls)
			if tc.storeErr != nil {
				broken := fakeGraphReader{
					run: func(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
						return nil, tc.storeErr
					},
				}
				wantFake, gotFake = broken, broken
			}

			wantMux := http.NewServeMux()
			(&CodeHandler{Neo4j: wantFake, Profile: tc.profile}).Mount(wantMux)
			want := serveMountedRequest(t, wantMux, "/api/v0/code/bundles", tc.body, tc.accept)

			gotMux := mountScanBundlesOnly(t, CodeGraphScanDeps{Neo4j: gotFake, Profile: tc.profile})
			got := serveMountedRequest(t, gotMux, "/api/v0/code/bundles", tc.body, tc.accept)

			if want.Code != got.Code {
				t.Fatalf("status differs: direct = %d, seam = %d; seam body = %s", want.Code, got.Code, got.Body.String())
			}
			if want.Body.String() != got.Body.String() {
				t.Errorf("body differs:\n direct %s\n seam   %s", want.Body.String(), got.Body.String())
			}

			switch tc.name {
			case "success/envelope", "success/plain":
				if got.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200; body = %s", got.Code, got.Body.String())
				}
				if !strings.Contains(got.Body.String(), "pkg-react") {
					t.Errorf("body = %s, want the catalog page", got.Body.String())
				}
			case "store-error/envelope":
				if got.Code != http.StatusInternalServerError {
					t.Fatalf("status = %d, want 500; body = %s", got.Code, got.Body.String())
				}
				if strings.Contains(got.Body.String(), "backend exploded") {
					t.Errorf("body leaks the backend error: %s", got.Body.String())
				}
			case "unscoped/envelope":
				if got.Code != http.StatusBadRequest {
					t.Fatalf("status = %d, want 400; body = %s", got.Code, got.Body.String())
				}
				if len(gotCalls) != 0 {
					t.Errorf("seam graph calls = %d, want no store call before validation", len(gotCalls))
				}
			}
		})
	}
}

// scanErrorReader serves tc.storeErr for every graph read.
func scanErrorReader(storeErr error) fakeGraphReader {
	return fakeGraphReader{
		run: func(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
			return nil, storeErr
		},
	}
}

// TestMountCodeComplexityMatchesDirectMountByteParity proves the
// complexity seam is a pure routing seam: for every wire shape (200 ranked
// list, 200 plain, fixed-500 store error with no backend leak, 404 unknown
// entity, 400 malformed body) the seam body is byte-identical to a direct
// CodeHandler.Mount serving the same request. The success legs pin the
// truncation contract: a limit-2 request over three rows returns two rows
// with truncated true.
func TestMountCodeComplexityMatchesDirectMountByteParity(t *testing.T) {
	t.Parallel()

	storeErr := errors.New("complexity parity probe: backend exploded")
	cases := []struct {
		name    string
		profile QueryProfile
		body    string
		accept  string
		reader  func() fakeGraphReader
	}{
		{
			name: "success-list/envelope", profile: ProfileLocalAuthoritative,
			body: scanComplexityBody, accept: querycontract.EnvelopeMIMEType,
			reader: scanComplexityReader,
		},
		{
			name: "success-list/plain", profile: ProfileLocalAuthoritative,
			body: scanComplexityBody, reader: scanComplexityReader,
		},
		{
			name: "store-error/envelope", profile: ProfileLocalAuthoritative,
			body: scanComplexityBody, accept: querycontract.EnvelopeMIMEType,
			reader: func() fakeGraphReader { return scanErrorReader(storeErr) },
		},
		{
			name: "unknown-entity/envelope", profile: ProfileLocalAuthoritative,
			body: `{"entity_id":"function:nope"}`, accept: querycontract.EnvelopeMIMEType,
			reader: func() fakeGraphReader {
				return fakeGraphReader{
					run: func(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
						return []map[string]any{}, nil
					},
				}
			},
		},
		{
			name: "malformed/envelope", profile: ProfileLocalAuthoritative,
			body: `{invalid`, accept: querycontract.EnvelopeMIMEType,
			reader: scanComplexityReader,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			wantMux := http.NewServeMux()
			(&CodeHandler{Neo4j: tc.reader(), Profile: tc.profile}).Mount(wantMux)
			want := serveMountedRequest(t, wantMux, "/api/v0/code/complexity", tc.body, tc.accept)

			gotMux := mountScanComplexityOnly(t, CodeGraphScanDeps{Neo4j: tc.reader(), Profile: tc.profile})
			got := serveMountedRequest(t, gotMux, "/api/v0/code/complexity", tc.body, tc.accept)

			if want.Code != got.Code {
				t.Fatalf("status differs: direct = %d, seam = %d; seam body = %s", want.Code, got.Code, got.Body.String())
			}
			if want.Body.String() != got.Body.String() {
				t.Errorf("body differs:\n direct %s\n seam   %s", want.Body.String(), got.Body.String())
			}

			switch tc.name {
			case "success-list/envelope", "success-list/plain":
				if got.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200; body = %s", got.Code, got.Body.String())
				}
				if !strings.Contains(got.Body.String(), `"truncated":true`) {
					t.Errorf("body = %s, want truncated true for a limit-2 request over three rows", got.Body.String())
				}
			case "store-error/envelope":
				if got.Code != http.StatusInternalServerError {
					t.Fatalf("status = %d, want 500; body = %s", got.Code, got.Body.String())
				}
				if strings.Contains(got.Body.String(), "backend exploded") {
					t.Errorf("body leaks the backend error: %s", got.Body.String())
				}
			case "unknown-entity/envelope":
				if got.Code != http.StatusNotFound {
					t.Fatalf("status = %d, want 404; body = %s", got.Code, got.Body.String())
				}
			case "malformed/envelope":
				if got.Code != http.StatusBadRequest {
					t.Fatalf("status = %d, want 400; body = %s", got.Code, got.Body.String())
				}
			}
		})
	}
}

// TestMountCodeQualityInspectMatchesDirectMountByteParity proves the
// quality seam is a pure routing seam: for every wire shape (200 candidate
// page, 200 plain, fixed-500 store error with no backend leak, nil-store
// 500, 400 unsupported check with no store call) the seam body is
// byte-identical to a direct CodeHandler.Mount serving the same request.
func TestMountCodeQualityInspectMatchesDirectMountByteParity(t *testing.T) {
	t.Parallel()

	storeErr := errors.New("quality parity probe: backend exploded")
	cases := []struct {
		name    string
		profile QueryProfile
		body    string
		accept  string
		reader  func(calls *int) fakeGraphReader
		wantNil bool
	}{
		{
			name: "success/envelope", profile: ProfileLocalAuthoritative,
			body: scanQualityBody, accept: querycontract.EnvelopeMIMEType,
			reader: func(_ *int) fakeGraphReader { return scanQualityReader() },
		},
		{
			name: "success/plain", profile: ProfileLocalAuthoritative,
			body:   scanQualityBody,
			reader: func(_ *int) fakeGraphReader { return scanQualityReader() },
		},
		{
			name: "store-error/envelope", profile: ProfileLocalAuthoritative,
			body: scanQualityBody, accept: querycontract.EnvelopeMIMEType,
			reader: func(_ *int) fakeGraphReader { return scanErrorReader(storeErr) },
		},
		{
			name: "nil-store/envelope", profile: ProfileLocalAuthoritative,
			body: scanQualityBody, accept: querycontract.EnvelopeMIMEType,
			reader:  func(_ *int) fakeGraphReader { return fakeGraphReader{} },
			wantNil: true,
		},
		{
			name: "bad-check/envelope", profile: ProfileLocalAuthoritative,
			body: `{"check":"nope","repo_id":"repo-1"}`, accept: querycontract.EnvelopeMIMEType,
			reader: func(calls *int) fakeGraphReader {
				return fakeGraphReader{
					run: func(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
						*calls++
						return scanQualityRows(), nil
					},
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var wantCalls, gotCalls int
			var wantStore, gotStore GraphQuery = tc.reader(&wantCalls), tc.reader(&gotCalls)
			if tc.wantNil {
				wantStore, gotStore = nil, nil
			}

			wantMux := http.NewServeMux()
			(&CodeHandler{Neo4j: wantStore, Profile: tc.profile}).Mount(wantMux)
			want := serveMountedRequest(t, wantMux, "/api/v0/code/quality/inspect", tc.body, tc.accept)

			gotMux := mountScanQualityOnly(t, CodeGraphScanDeps{Neo4j: gotStore, Profile: tc.profile})
			got := serveMountedRequest(t, gotMux, "/api/v0/code/quality/inspect", tc.body, tc.accept)

			if want.Code != got.Code {
				t.Fatalf("status differs: direct = %d, seam = %d; seam body = %s", want.Code, got.Code, got.Body.String())
			}
			if want.Body.String() != got.Body.String() {
				t.Errorf("body differs:\n direct %s\n seam   %s", want.Body.String(), got.Body.String())
			}

			switch tc.name {
			case "success/envelope", "success/plain":
				if got.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200; body = %s", got.Code, got.Body.String())
				}
				if !strings.Contains(got.Body.String(), "function:checkout") {
					t.Errorf("body = %s, want the candidate page", got.Body.String())
				}
			case "store-error/envelope":
				if got.Code != http.StatusInternalServerError {
					t.Fatalf("status = %d, want 500; body = %s", got.Code, got.Body.String())
				}
				if strings.Contains(got.Body.String(), "backend exploded") {
					t.Errorf("body leaks the backend error: %s", got.Body.String())
				}
			case "nil-store/envelope":
				if got.Code != http.StatusInternalServerError {
					t.Fatalf("status = %d, want 500; body = %s", got.Code, got.Body.String())
				}
			case "bad-check/envelope":
				if got.Code != http.StatusBadRequest {
					t.Fatalf("status = %d, want 400; body = %s", got.Code, got.Body.String())
				}
				if gotCalls != 0 {
					t.Errorf("seam store calls = %d, want no store call before validation", gotCalls)
				}
			}
		})
	}
}

// TestMountCodeImportsInvestigateMatchesDirectMountByteParity proves the
// imports seam is a pure routing seam: for every wire shape (200 bounded
// page, 200 plain, fixed-500 store error with no backend leak, nil-store
// 503, 400 validation failure) the seam body is byte-identical to a direct
// CodeHandler.Mount serving the same request. The success legs pin the
// page contract: a limit-1 request over two rows returns one dependency
// with truncated true.
func TestMountCodeImportsInvestigateMatchesDirectMountByteParity(t *testing.T) {
	t.Parallel()

	storeErr := errors.New("imports parity probe: backend exploded")
	cases := []struct {
		name    string
		profile QueryProfile
		body    string
		accept  string
		reader  func() fakeGraphReader
		wantNil bool
	}{
		{
			name: "success/envelope", profile: ProfileLocalAuthoritative,
			body: scanImportsBody, accept: querycontract.EnvelopeMIMEType,
			reader: scanImportsReader,
		},
		{
			name: "success/plain", profile: ProfileLocalAuthoritative,
			body:   scanImportsBody,
			reader: scanImportsReader,
		},
		{
			name: "store-error/envelope", profile: ProfileLocalAuthoritative,
			body: scanImportsBody, accept: querycontract.EnvelopeMIMEType,
			reader: func() fakeGraphReader { return scanErrorReader(storeErr) },
		},
		{
			name: "nil-store/envelope", profile: ProfileLocalAuthoritative,
			body: scanImportsBody, accept: querycontract.EnvelopeMIMEType,
			reader:  scanImportsReader,
			wantNil: true,
		},
		{
			name: "validation/envelope", profile: ProfileLocalAuthoritative,
			body: `{}`, accept: querycontract.EnvelopeMIMEType,
			reader: scanImportsReader,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var wantStore, gotStore GraphQuery = tc.reader(), tc.reader()
			if tc.wantNil {
				wantStore, gotStore = nil, nil
			}

			wantMux := http.NewServeMux()
			(&CodeHandler{Neo4j: wantStore, Profile: tc.profile}).Mount(wantMux)
			want := serveMountedRequest(t, wantMux, "/api/v0/code/imports/investigate", tc.body, tc.accept)

			gotMux := mountScanImportsOnly(t, CodeGraphScanDeps{Neo4j: gotStore, Profile: tc.profile})
			got := serveMountedRequest(t, gotMux, "/api/v0/code/imports/investigate", tc.body, tc.accept)

			if want.Code != got.Code {
				t.Fatalf("status differs: direct = %d, seam = %d; seam body = %s", want.Code, got.Code, got.Body.String())
			}
			if want.Body.String() != got.Body.String() {
				t.Errorf("body differs:\n direct %s\n seam   %s", want.Body.String(), got.Body.String())
			}

			switch tc.name {
			case "success/envelope", "success/plain":
				if got.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200; body = %s", got.Code, got.Body.String())
				}
				if !strings.Contains(got.Body.String(), `"truncated":true`) {
					t.Errorf("body = %s, want truncated true for a limit-1 request over two rows", got.Body.String())
				}
			case "store-error/envelope":
				if got.Code != http.StatusInternalServerError {
					t.Fatalf("status = %d, want 500; body = %s", got.Code, got.Body.String())
				}
				if strings.Contains(got.Body.String(), "backend exploded") {
					t.Errorf("body leaks the backend error: %s", got.Body.String())
				}
			case "nil-store/envelope":
				if got.Code != http.StatusServiceUnavailable {
					t.Fatalf("status = %d, want 503; body = %s", got.Code, got.Body.String())
				}
			case "validation/envelope":
				if got.Code != http.StatusBadRequest {
					t.Fatalf("status = %d, want 400; body = %s", got.Code, got.Body.String())
				}
			}
		})
	}
}
