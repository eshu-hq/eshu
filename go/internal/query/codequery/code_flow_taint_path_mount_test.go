// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/codemodel"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
)

// taintPathMountBody is the canonical taint-path request used by every
// mount test below: repo-1 exists in the shared admission fixture model.
const taintPathMountBody = `{"repo_id":"repo-1","language":"go","symbol":"handle","limit":5}`

// mountTaintPathOnly mounts the taint-path seam under test and fails the
// test on mount error, so each test starts from a successfully mounted mux.
func mountTaintPathOnly(t *testing.T, deps CodeFlowDeps) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := MountCodeFlowTaintPath(mux, deps); err != nil {
		t.Fatalf("MountCodeFlowTaintPath() error = %v", err)
	}
	return mux
}

// staleTaintPathFixtureModel is the admission fixture with stale freshness,
// so the taint stale-surfacing leg proves coverage stays derived (taint
// paths are reducer-owned evidence) while truth freshness reports stale.
func staleTaintPathFixtureModel() codemodel.CodeFlowReadModel {
	model := codeFlowAdmissionFixtureModel()
	model.Freshness = FreshnessStale
	model.FreshnessDetail = "probe: active generation is stale"
	return model
}

// TestMountCodeFlowTaintPathRegistersOnlyTaintPath proves the seam mounts
// exactly one route: taint-path serves through it while the other three
// code-flow routes stay unregistered (404) on the same mux.
func TestMountCodeFlowTaintPathRegistersOnlyTaintPath(t *testing.T) {
	t.Parallel()

	mux := mountTaintPathOnly(t, CodeFlowDeps{
		CodeFlow: &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()},
		Profile:  ProfileLocalAuthoritative,
	})

	rec := serveMountedRequest(t, mux, "/api/v0/code/flow/taint-path", taintPathMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("taint-path status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	for _, other := range []string{
		"/api/v0/code/flow/cfg-summary",
		"/api/v0/code/flow/reaching-def",
		"/api/v0/code/flow/pdg-summary",
	} {
		otherRec := serveMountedRequest(t, mux, other, taintPathMountBody, querycontract.EnvelopeMIMEType)
		if otherRec.Code != http.StatusNotFound {
			t.Errorf("%s status = %d, want 404 (seam must not register it); body = %s", other, otherRec.Code, otherRec.Body.String())
		}
	}
}

// TestMountCodeFlowTaintPathNilMuxRegistersNothing proves a nil mux is a
// mount error, so callers cannot silently run with no route registered.
func TestMountCodeFlowTaintPathNilMuxRegistersNothing(t *testing.T) {
	t.Parallel()

	err := MountCodeFlowTaintPath(nil, CodeFlowDeps{
		CodeFlow: &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()},
		Profile:  ProfileLocalAuthoritative,
	})
	if err == nil {
		t.Fatal("MountCodeFlowTaintPath(nil, _) = nil, want a non-nil error")
	}
}

// TestMountCodeFlowTaintPathEmptyProfileServes200Not501 proves the mount
// defaults an empty Profile to production: the request serves 200 with the
// taint-path capability instead of failing the profile gate.
func TestMountCodeFlowTaintPathEmptyProfileServes200Not501(t *testing.T) {
	t.Parallel()

	mux := mountTaintPathOnly(t, CodeFlowDeps{
		CodeFlow: &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()},
	})

	rec := serveMountedRequest(t, mux, "/api/v0/code/flow/taint-path", taintPathMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty-profile status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	env := decodeCodeFlowEnvelope(t, rec)
	if env.Truth == nil || env.Truth.Capability != CodeFlowTaintPathCapability {
		t.Fatalf("truth = %#v, want taint-path capability", env.Truth)
	}
	if env.Truth.Profile != ProfileProduction {
		t.Fatalf("truth profile = %q, want %q (empty deps profile must default to production)", env.Truth.Profile, ProfileProduction)
	}
}

// TestMountCodeFlowTaintPathNonEmptyProfilePassesThrough proves the mount
// leaves a non-empty Profile alone: local_lightweight has no support for
// taint-path (capability matrix: unsupported), so it must still answer
// 501 through the seam.
func TestMountCodeFlowTaintPathNonEmptyProfilePassesThrough(t *testing.T) {
	t.Parallel()

	mux := mountTaintPathOnly(t, CodeFlowDeps{
		CodeFlow: &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()},
		Profile:  querycontract.ProfileLocalLightweight,
	})

	rec := serveMountedRequest(t, mux, "/api/v0/code/flow/taint-path", taintPathMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("lightweight status = %d, want 501; body = %s", rec.Code, rec.Body.String())
	}
}

// taintPathParityCase is one byte-parity comparison between the seam mount
// and a direct CodeHandler.Mount serving the same taint-path request.
type taintPathParityCase struct {
	name    string
	profile QueryProfile
	body    string
	accept  string
	store   func() *fakeCodeFlowStore
	wantNil bool
}

// TestMountCodeFlowTaintPathMatchesDirectMountByteParity proves the seam is
// a pure routing seam: for every wire shape (200 envelope, 200 plain,
// fixed-500 store error with no backend leak, nil-store 503, unsupported
// language 200 without a store call, stale-model 200 with freshness
// surfacing) the seam body is byte-identical to a direct CodeHandler.Mount
// serving the same request. The success legs additionally pin the
// kind-specific truth: derived reducer evidence with a hybrid basis, and
// stale freshness surfaced while coverage stays derived.
func TestMountCodeFlowTaintPathMatchesDirectMountByteParity(t *testing.T) {
	t.Parallel()

	storeErr := errors.New("taint-path parity probe: backend exploded")
	cases := []taintPathParityCase{
		{
			name:    "success/envelope",
			profile: ProfileLocalAuthoritative,
			body:    taintPathMountBody,
			accept:  querycontract.EnvelopeMIMEType,
			store:   func() *fakeCodeFlowStore { return &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()} },
		},
		{
			name:    "success/plain",
			profile: ProfileLocalAuthoritative,
			body:    taintPathMountBody,
			store:   func() *fakeCodeFlowStore { return &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()} },
		},
		{
			name:    "store-error/envelope",
			profile: ProfileLocalAuthoritative,
			body:    taintPathMountBody,
			accept:  querycontract.EnvelopeMIMEType,
			store:   func() *fakeCodeFlowStore { return &fakeCodeFlowStore{err: storeErr} },
		},
		{
			name:    "nil-store/envelope",
			profile: ProfileLocalAuthoritative,
			body:    taintPathMountBody,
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
		{
			name:    "stale-model/envelope",
			profile: ProfileLocalAuthoritative,
			body:    taintPathMountBody,
			accept:  querycontract.EnvelopeMIMEType,
			store:   func() *fakeCodeFlowStore { return &fakeCodeFlowStore{model: staleTaintPathFixtureModel()} },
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
			want := serveMountedRequest(t, wantMux, "/api/v0/code/flow/taint-path", tc.body, tc.accept)

			gotMux := mountTaintPathOnly(t, CodeFlowDeps{CodeFlow: gotStore, Profile: tc.profile})
			got := serveMountedRequest(t, gotMux, "/api/v0/code/flow/taint-path", tc.body, tc.accept)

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
				if env.Truth == nil || env.Truth.Basis != TruthBasisHybrid {
					t.Errorf("truth basis = %#v, want hybrid (taint paths are reducer-owned evidence)", env.Truth)
				}
				data, ok := env.Data.(map[string]any)
				if !ok {
					t.Fatalf("env.Data type = %T, want map[string]any", env.Data)
				}
				paths, ok := data["paths"].([]any)
				if !ok || len(paths) == 0 {
					t.Fatalf("data.paths = %v, want the taint projection key", data["paths"])
				}
				first, ok := paths[0].(map[string]any)
				if !ok || first["fact_label"] != "derived_reducer_evidence" {
					t.Errorf("first path = %v, want fact_label derived_reducer_evidence", paths[0])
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
			case "stale-model/envelope":
				if got.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200; body = %s", got.Code, got.Body.String())
				}
				env := decodeCodeFlowEnvelope(t, got)
				data, ok := env.Data.(map[string]any)
				if !ok {
					t.Fatalf("env.Data type = %T, want map[string]any", env.Data)
				}
				coverage, ok := data["coverage"].(map[string]any)
				if !ok || coverage["state"] != "derived" {
					t.Errorf("coverage = %v, want state derived (taint stays derived even when stale)", data["coverage"])
				}
				if env.Truth == nil || string(env.Truth.Freshness.State) != string(FreshnessStale) {
					t.Errorf("truth freshness = %#v, want stale surfaced", env.Truth)
				}
			}
		})
	}
}

// TestMountCodeFlowTaintPathForwardsGraphAndContentReaders pins the reader
// forwarding the byte-parity legs above cannot see: every parity case wires
// Neo4j/Content nil on both sides, and the canonical "repo-1" selector
// short-circuits before touching either reader, so dropping Neo4j or Content
// from the mount's CodeHandler construction would stay green. These two legs
// send the non-canonical "payments" alias through fakes that resolve it to
// repository:r_payments, one leg through the graph reader only (Content nil)
// and one through the content reader only (Neo4j nil). Dropping the matching
// forwarded field turns its leg from 200 into a selector failure, and the
// recorded store filter proves the alias actually resolved.
func TestMountCodeFlowTaintPathForwardsGraphAndContentReaders(t *testing.T) {
	t.Parallel()

	const aliasBody = `{"repo_id":"payments","language":"go","symbol":"handle","limit":5}`

	t.Run("graph", func(t *testing.T) {
		t.Parallel()

		store := &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()}
		mux := mountTaintPathOnly(t, CodeFlowDeps{
			CodeFlow: store,
			Neo4j: fakeGraphReader{
				run: func(_ context.Context, _ string, params map[string]any) ([]map[string]any, error) {
					if params["repo_selector"] != "payments" {
						return nil, nil
					}
					return []map[string]any{{"id": "repository:r_payments", "name": "payments", "match_basis": "name"}}, nil
				},
			},
			Profile: ProfileLocalAuthoritative,
		})

		rec := serveMountedRequest(t, mux, "/api/v0/code/flow/taint-path", aliasBody, querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusOK {
			t.Fatalf("graph-leg status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		if !store.called {
			t.Fatal("graph-leg store not called, want the alias resolved through the forwarded graph reader first")
		}
		if got := store.last.RepoID; got != "repository:r_payments" {
			t.Fatalf("graph-leg store filter repo = %q, want %q (alias must resolve through the forwarded graph reader)", got, "repository:r_payments")
		}
	})

	t.Run("content", func(t *testing.T) {
		t.Parallel()

		store := &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()}
		mux := mountTaintPathOnly(t, CodeFlowDeps{
			CodeFlow: store,
			Content: content.FakePortContentStore{
				Repositories: []querycontract.RepositoryCatalogEntry{
					{ID: "repository:r_payments", Name: "payments", RepoSlug: "acme/payments", LocalPath: "/src/payments"},
				},
			},
			Profile: ProfileLocalAuthoritative,
		})

		rec := serveMountedRequest(t, mux, "/api/v0/code/flow/taint-path", aliasBody, querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusOK {
			t.Fatalf("content-leg status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		if !store.called {
			t.Fatal("content-leg store not called, want the alias resolved through the forwarded content reader first")
		}
		if got := store.last.RepoID; got != "repository:r_payments" {
			t.Fatalf("content-leg store filter repo = %q, want %q (alias must resolve through the forwarded content reader)", got, "repository:r_payments")
		}
	})
}
