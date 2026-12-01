// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// cfgSummaryMountBody is the canonical cfg-summary request used by every
// mount test below: repo-1 exists in the shared admission fixture model.
const cfgSummaryMountBody = `{"repo_id":"repo-1","language":"go","symbol":"handle","limit":5}`

// mountCfgSummaryOnly mounts the cfg-summary seam under test and fails the
// test on mount error, so each test starts from a successfully mounted mux.
func mountCfgSummaryOnly(t *testing.T, deps CodeFlowCfgSummaryDeps) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := MountCodeFlowCfgSummary(mux, deps); err != nil {
		t.Fatalf("MountCodeFlowCfgSummary() error = %v", err)
	}
	return mux
}

// serveMountedRequest serves one POST through mux, setting Accept only when
// accept is non-empty (empty accept exercises the plain wire shape).
func serveMountedRequest(t *testing.T, mux *http.ServeMux, path, body, accept string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// TestMountCodeFlowCfgSummaryRegistersOnlyCfgSummary proves the seam mounts
// exactly one route: cfg-summary serves through it while the other three
// Code-flow routes stay unregistered (404) on the same mux.
func TestMountCodeFlowCfgSummaryRegistersOnlyCfgSummary(t *testing.T) {
	t.Parallel()

	mux := mountCfgSummaryOnly(t, CodeFlowCfgSummaryDeps{
		CodeFlow: &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()},
		Profile:  ProfileLocalAuthoritative,
	})

	rec := serveMountedRequest(t, mux, "/api/v0/code/flow/cfg-summary", cfgSummaryMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("cfg-summary status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	for _, other := range []string{
		"/api/v0/code/flow/taint-path",
		"/api/v0/code/flow/reaching-def",
		"/api/v0/code/flow/pdg-summary",
	} {
		otherRec := serveMountedRequest(t, mux, other, cfgSummaryMountBody, querycontract.EnvelopeMIMEType)
		if otherRec.Code != http.StatusNotFound {
			t.Errorf("%s status = %d, want 404 (seam must not register it); body = %s", other, otherRec.Code, otherRec.Body.String())
		}
	}
}

// TestMountCodeFlowCfgSummaryNilMuxRegistersNothing proves a nil mux is a
// mount error, so callers cannot silently run with no route registered.
func TestMountCodeFlowCfgSummaryNilMuxRegistersNothing(t *testing.T) {
	t.Parallel()

	err := MountCodeFlowCfgSummary(nil, CodeFlowCfgSummaryDeps{
		CodeFlow: &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()},
		Profile:  ProfileLocalAuthoritative,
	})
	if err == nil {
		t.Fatal("MountCodeFlowCfgSummary(nil, _) = nil, want a non-nil error")
	}
}

// TestMountCodeFlowCfgSummaryEmptyProfileServes200Not501 proves the mount
// defaults an empty Profile to production: the request serves 200 with the
// cfg-summary capability instead of failing the profile gate.
func TestMountCodeFlowCfgSummaryEmptyProfileServes200Not501(t *testing.T) {
	t.Parallel()

	mux := mountCfgSummaryOnly(t, CodeFlowCfgSummaryDeps{
		CodeFlow: &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()},
	})

	rec := serveMountedRequest(t, mux, "/api/v0/code/flow/cfg-summary", cfgSummaryMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty-profile status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	env := decodeCodeFlowEnvelope(t, rec)
	if env.Truth == nil || env.Truth.Capability != CodeFlowCFGSummaryCapability {
		t.Fatalf("truth = %#v, want cfg-summary capability", env.Truth)
	}
	if env.Truth.Profile != ProfileProduction {
		t.Fatalf("truth profile = %q, want %q (empty deps profile must default to production)", env.Truth.Profile, ProfileProduction)
	}
}

// TestMountCodeFlowCfgSummaryNonEmptyProfilePassesThrough proves the mount
// leaves a non-empty Profile alone: local_lightweight has no ceiling for
// cfg-summary, so it must still answer 501 through the seam.
func TestMountCodeFlowCfgSummaryNonEmptyProfilePassesThrough(t *testing.T) {
	t.Parallel()

	mux := mountCfgSummaryOnly(t, CodeFlowCfgSummaryDeps{
		CodeFlow: &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()},
		Profile:  querycontract.ProfileLocalLightweight,
	})

	rec := serveMountedRequest(t, mux, "/api/v0/code/flow/cfg-summary", cfgSummaryMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("lightweight status = %d, want 501; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "unsupported_capability") {
		t.Errorf("lightweight body = %s, want the unsupported_capability envelope", rec.Body.String())
	}
}

// cfgSummaryParityCase is one byte-parity comparison between the seam mount
// and a direct CodeHandler.Mount serving the same cfg-summary request.
type cfgSummaryParityCase struct {
	name    string
	profile QueryProfile
	body    string
	accept  string
	store   func() *fakeCodeFlowStore
	wantNil bool
}

// TestMountCodeFlowCfgSummaryMatchesDirectMountByteParity proves the seam is
// a pure routing seam: for every wire shape (200 envelope, 200 plain,
// fixed-500 store error with no backend leak, nil-store 503, unsupported
// language 200 without a store call) the seam body is byte-identical to a
// direct CodeHandler.Mount serving the same request.
func TestMountCodeFlowCfgSummaryMatchesDirectMountByteParity(t *testing.T) {
	t.Parallel()

	storeErr := errors.New("cfg-summary parity probe: backend exploded")
	cases := []cfgSummaryParityCase{
		{
			name:    "success/envelope",
			profile: ProfileLocalAuthoritative,
			body:    cfgSummaryMountBody,
			accept:  querycontract.EnvelopeMIMEType,
			store:   func() *fakeCodeFlowStore { return &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()} },
		},
		{
			name:    "success/plain",
			profile: ProfileLocalAuthoritative,
			body:    cfgSummaryMountBody,
			store:   func() *fakeCodeFlowStore { return &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()} },
		},
		{
			name:    "store-error/envelope",
			profile: ProfileLocalAuthoritative,
			body:    cfgSummaryMountBody,
			accept:  querycontract.EnvelopeMIMEType,
			store:   func() *fakeCodeFlowStore { return &fakeCodeFlowStore{err: storeErr} },
		},
		{
			name:    "store-error/plain",
			profile: ProfileLocalAuthoritative,
			body:    cfgSummaryMountBody,
			store:   func() *fakeCodeFlowStore { return &fakeCodeFlowStore{err: storeErr} },
		},
		{
			name:    "nil-store/envelope",
			profile: ProfileLocalAuthoritative,
			body:    cfgSummaryMountBody,
			accept:  querycontract.EnvelopeMIMEType,
			wantNil: true,
		},
		{
			name:    "unsupported-language/envelope",
			profile: ProfileLocalAuthoritative,
			body:    `{"repo_id":"repo-1","language":"ruby","symbol":"handle","limit":5}`,
			accept:  querycontract.EnvelopeMIMEType,
			store:   func() *fakeCodeFlowStore { return &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()} },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var wantStore, gotStore CodeFlowStore
			if !tc.wantNil {
				wantStore = tc.store()
				gotStore = tc.store()
			}

			wantMux := http.NewServeMux()
			(&CodeHandler{CodeFlow: wantStore, Profile: tc.profile}).Mount(wantMux)
			want := serveMountedRequest(t, wantMux, "/api/v0/code/flow/cfg-summary", tc.body, tc.accept)

			gotMux := mountCfgSummaryOnly(t, CodeFlowCfgSummaryDeps{CodeFlow: gotStore, Profile: tc.profile})
			got := serveMountedRequest(t, gotMux, "/api/v0/code/flow/cfg-summary", tc.body, tc.accept)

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
			case "store-error/envelope", "store-error/plain":
				if got.Code != http.StatusInternalServerError {
					t.Fatalf("status = %d, want 500; body = %s", got.Code, got.Body.String())
				}
				if !strings.Contains(got.Body.String(), "code-flow read failed") {
					t.Errorf("body = %s, want the fixed %q", got.Body.String(), "code-flow read failed")
				}
				if strings.Contains(got.Body.String(), "backend exploded") {
					t.Errorf("body leaks the backend error: %s", got.Body.String())
				}
			case "nil-store/envelope":
				if got.Code != http.StatusServiceUnavailable {
					t.Fatalf("status = %d, want 503; body = %s", got.Code, got.Body.String())
				}
				if !strings.Contains(got.Body.String(), "code-flow store is unavailable") {
					t.Errorf("body = %s, want the fixed %q", got.Body.String(), "code-flow store is unavailable")
				}
			case "unsupported-language/envelope":
				if got.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200; body = %s", got.Code, got.Body.String())
				}
				if !strings.Contains(got.Body.String(), `"unsupported"`) {
					t.Errorf("body = %s, want the unsupported coverage state", got.Body.String())
				}
				if s, ok := gotStore.(*fakeCodeFlowStore); ok && s.called {
					t.Error("store called for unsupported language, want short-circuit")
				}
			}
		})
	}
}
