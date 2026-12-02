// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"errors"
	"net/http"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// reachingDefMountBody is the canonical reaching-def request used by every
// mount test below: repo-1 exists in the shared admission fixture model.
const reachingDefMountBody = `{"repo_id":"repo-1","language":"go","symbol":"handle","limit":5}`

// mountReachingDefOnly mounts the reaching-def seam under test and fails the
// test on mount error, so each test starts from a successfully mounted mux.
func mountReachingDefOnly(t *testing.T, deps CodeFlowDeps) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := MountCodeFlowReachingDef(mux, deps); err != nil {
		t.Fatalf("MountCodeFlowReachingDef() error = %v", err)
	}
	return mux
}

// TestMountCodeFlowReachingDefRegistersOnlyReachingDef proves the seam mounts
// exactly one route: reaching-def serves through it while the other three
// code-flow routes stay unregistered (404) on the same mux.
func TestMountCodeFlowReachingDefRegistersOnlyReachingDef(t *testing.T) {
	t.Parallel()

	mux := mountReachingDefOnly(t, CodeFlowDeps{
		CodeFlow: &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()},
		Profile:  ProfileLocalAuthoritative,
	})

	rec := serveMountedRequest(t, mux, "/api/v0/code/flow/reaching-def", reachingDefMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("reaching-def status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	for _, other := range []string{
		"/api/v0/code/flow/cfg-summary",
		"/api/v0/code/flow/taint-path",
		"/api/v0/code/flow/pdg-summary",
	} {
		otherRec := serveMountedRequest(t, mux, other, reachingDefMountBody, querycontract.EnvelopeMIMEType)
		if otherRec.Code != http.StatusNotFound {
			t.Errorf("%s status = %d, want 404 (seam must not register it); body = %s", other, otherRec.Code, otherRec.Body.String())
		}
	}
}

// TestMountCodeFlowReachingDefNilMuxRegistersNothing proves a nil mux is a
// mount error, so callers cannot silently run with no route registered.
func TestMountCodeFlowReachingDefNilMuxRegistersNothing(t *testing.T) {
	t.Parallel()

	err := MountCodeFlowReachingDef(nil, CodeFlowDeps{
		CodeFlow: &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()},
		Profile:  ProfileLocalAuthoritative,
	})
	if err == nil {
		t.Fatal("MountCodeFlowReachingDef(nil, _) = nil, want a non-nil error")
	}
}

// TestMountCodeFlowReachingDefEmptyProfileServes200Not501 proves the mount
// defaults an empty Profile to production: the request serves 200 with the
// reaching-def capability instead of failing the profile gate.
func TestMountCodeFlowReachingDefEmptyProfileServes200Not501(t *testing.T) {
	t.Parallel()

	mux := mountReachingDefOnly(t, CodeFlowDeps{
		CodeFlow: &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()},
	})

	rec := serveMountedRequest(t, mux, "/api/v0/code/flow/reaching-def", reachingDefMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty-profile status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	env := decodeCodeFlowEnvelope(t, rec)
	if env.Truth == nil || env.Truth.Capability != CodeFlowReachingDefCapability {
		t.Fatalf("truth = %#v, want reaching-def capability", env.Truth)
	}
	if env.Truth.Profile != ProfileProduction {
		t.Fatalf("truth profile = %q, want %q (empty deps profile must default to production)", env.Truth.Profile, ProfileProduction)
	}
}

// TestMountCodeFlowReachingDefNonEmptyProfilePassesThrough proves the mount
// leaves a non-empty Profile alone: local_lightweight has no support for
// reaching-def (capability matrix: unsupported), so it must still answer
// 501 through the seam.
func TestMountCodeFlowReachingDefNonEmptyProfilePassesThrough(t *testing.T) {
	t.Parallel()

	mux := mountReachingDefOnly(t, CodeFlowDeps{
		CodeFlow: &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()},
		Profile:  querycontract.ProfileLocalLightweight,
	})

	rec := serveMountedRequest(t, mux, "/api/v0/code/flow/reaching-def", reachingDefMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("lightweight status = %d, want 501; body = %s", rec.Code, rec.Body.String())
	}
}

// reachingDefParityCase is one byte-parity comparison between the seam mount
// and a direct CodeHandler.Mount serving the same reaching-def request.
type reachingDefParityCase struct {
	name    string
	profile QueryProfile
	body    string
	accept  string
	store   func() *fakeCodeFlowStore
	wantNil bool
}

// TestMountCodeFlowReachingDefMatchesDirectMountByteParity proves the seam is
// a pure routing seam: for every wire shape (200 envelope, 200 plain,
// fixed-500 store error with no backend leak, nil-store 503, unsupported
// language 200 without a store call) the seam body is byte-identical to a
// direct CodeHandler.Mount serving the same request. The success legs
// additionally pin the kind-specific truth: exact definitions with a
// content-index basis.
func TestMountCodeFlowReachingDefMatchesDirectMountByteParity(t *testing.T) {
	t.Parallel()

	storeErr := errors.New("reaching-def parity probe: backend exploded")
	cases := []reachingDefParityCase{
		{
			name:    "success/envelope",
			profile: ProfileLocalAuthoritative,
			body:    reachingDefMountBody,
			accept:  querycontract.EnvelopeMIMEType,
			store:   func() *fakeCodeFlowStore { return &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()} },
		},
		{
			name:    "success/plain",
			profile: ProfileLocalAuthoritative,
			body:    reachingDefMountBody,
			store:   func() *fakeCodeFlowStore { return &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()} },
		},
		{
			name:    "store-error/envelope",
			profile: ProfileLocalAuthoritative,
			body:    reachingDefMountBody,
			accept:  querycontract.EnvelopeMIMEType,
			store:   func() *fakeCodeFlowStore { return &fakeCodeFlowStore{err: storeErr} },
		},
		{
			name:    "nil-store/envelope",
			profile: ProfileLocalAuthoritative,
			body:    reachingDefMountBody,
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
			want := serveMountedRequest(t, wantMux, "/api/v0/code/flow/reaching-def", tc.body, tc.accept)

			gotMux := mountReachingDefOnly(t, CodeFlowDeps{CodeFlow: gotStore, Profile: tc.profile})
			got := serveMountedRequest(t, gotMux, "/api/v0/code/flow/reaching-def", tc.body, tc.accept)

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
				env := decodeCodeFlowEnvelope(t, got)
				if env.Truth == nil || env.Truth.Basis != TruthBasisContentIndex {
					t.Errorf("truth basis = %#v, want content_index (reaching definitions are exact parser facts)", env.Truth)
				}
				data, ok := env.Data.(map[string]any)
				if !ok {
					t.Fatalf("env.Data type = %T, want map[string]any", env.Data)
				}
				definitions, ok := data["definitions"].([]any)
				if !ok || len(definitions) == 0 {
					t.Fatalf("data.definitions = %v, want the reaching-def projection key", data["definitions"])
				}
				first, ok := definitions[0].(map[string]any)
				if !ok || first["fact_label"] != "exact_parser_fact" {
					t.Errorf("first definition = %v, want fact_label exact_parser_fact", definitions[0])
				}
			case "success/plain":
				if got.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200; body = %s", got.Code, got.Body.String())
				}
			case "store-error/envelope":
				if got.Code != http.StatusInternalServerError {
					t.Fatalf("status = %d, want 500; body = %s", got.Code, got.Body.String())
				}
			case "nil-store/envelope":
				if got.Code != http.StatusServiceUnavailable {
					t.Fatalf("status = %d, want 503; body = %s", got.Code, got.Body.String())
				}
			case "unsupported-language/envelope":
				if got.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200; body = %s", got.Code, got.Body.String())
				}
				if s, ok := gotStore.(*fakeCodeFlowStore); ok && s.called {
					t.Error("store called for unsupported language, want short-circuit")
				}
			}
		})
	}
}
