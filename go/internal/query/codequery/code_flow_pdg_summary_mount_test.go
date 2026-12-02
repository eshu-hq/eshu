// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
)

// pdgSummaryMountBody is the canonical pdg-summary request used by every
// mount test below: repo-1 exists in the shared admission fixture model.
const pdgSummaryMountBody = `{"repo_id":"repo-1","language":"go","symbol":"handle","limit":5}`

// mountPdgSummaryOnly mounts the pdg-summary seam under test and fails the
// test on mount error, so each test starts from a successfully mounted mux.
func mountPdgSummaryOnly(t *testing.T, deps CodeFlowDeps) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := MountCodeFlowPdgSummary(mux, deps); err != nil {
		t.Fatalf("MountCodeFlowPdgSummary() error = %v", err)
	}
	return mux
}

// TestMountCodeFlowPdgSummaryRegistersOnlyPdgSummary proves the seam mounts
// exactly one route: pdg-summary serves through it while the other three
// code-flow routes stay unregistered (404) on the same mux.
func TestMountCodeFlowPdgSummaryRegistersOnlyPdgSummary(t *testing.T) {
	t.Parallel()

	mux := mountPdgSummaryOnly(t, CodeFlowDeps{
		CodeFlow: &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()},
		Profile:  ProfileLocalAuthoritative,
	})

	rec := serveMountedRequest(t, mux, "/api/v0/code/flow/pdg-summary", pdgSummaryMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("pdg-summary status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	for _, other := range []string{
		"/api/v0/code/flow/cfg-summary",
		"/api/v0/code/flow/taint-path",
		"/api/v0/code/flow/reaching-def",
	} {
		otherRec := serveMountedRequest(t, mux, other, pdgSummaryMountBody, querycontract.EnvelopeMIMEType)
		if otherRec.Code != http.StatusNotFound {
			t.Errorf("%s status = %d, want 404 (seam must not register it); body = %s", other, otherRec.Code, otherRec.Body.String())
		}
	}
}

// TestMountCodeFlowPdgSummaryNilMuxRegistersNothing proves a nil mux is a
// mount error, so callers cannot silently run with no route registered.
func TestMountCodeFlowPdgSummaryNilMuxRegistersNothing(t *testing.T) {
	t.Parallel()

	err := MountCodeFlowPdgSummary(nil, CodeFlowDeps{
		CodeFlow: &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()},
		Profile:  ProfileLocalAuthoritative,
	})
	if err == nil {
		t.Fatal("MountCodeFlowPdgSummary(nil, _) = nil, want a non-nil error")
	}
}

// TestMountCodeFlowPdgSummaryEmptyProfileServes200Not501 proves the mount
// defaults an empty Profile to production: the request serves 200 with the
// pdg-summary capability instead of failing the profile gate.
func TestMountCodeFlowPdgSummaryEmptyProfileServes200Not501(t *testing.T) {
	t.Parallel()

	mux := mountPdgSummaryOnly(t, CodeFlowDeps{
		CodeFlow: &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()},
	})

	rec := serveMountedRequest(t, mux, "/api/v0/code/flow/pdg-summary", pdgSummaryMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty-profile status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	env := decodeCodeFlowEnvelope(t, rec)
	if env.Truth == nil || env.Truth.Capability != CodeFlowPDGSummaryCapability {
		t.Fatalf("truth = %#v, want pdg-summary capability", env.Truth)
	}
	if env.Truth.Profile != ProfileProduction {
		t.Fatalf("truth profile = %q, want %q (empty deps profile must default to production)", env.Truth.Profile, ProfileProduction)
	}
}

// TestMountCodeFlowPdgSummaryNonEmptyProfilePassesThrough proves the mount
// leaves a non-empty Profile alone: local_lightweight has no support for
// pdg-summary (capability matrix: unsupported), so it must still answer
// 501 through the seam.
func TestMountCodeFlowPdgSummaryNonEmptyProfilePassesThrough(t *testing.T) {
	t.Parallel()

	mux := mountPdgSummaryOnly(t, CodeFlowDeps{
		CodeFlow: &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()},
		Profile:  querycontract.ProfileLocalLightweight,
	})

	rec := serveMountedRequest(t, mux, "/api/v0/code/flow/pdg-summary", pdgSummaryMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("lightweight status = %d, want 501; body = %s", rec.Code, rec.Body.String())
	}
}

// pdgSummaryParityCase is one byte-parity comparison between the seam mount
// and a direct CodeHandler.Mount serving the same pdg-summary request.
type pdgSummaryParityCase struct {
	name    string
	profile QueryProfile
	body    string
	accept  string
	store   func() *fakeCodeFlowStore
	wantNil bool
}

// TestMountCodeFlowPdgSummaryMatchesDirectMountByteParity proves the seam is
// a pure routing seam: for every wire shape (200 envelope, 200 plain,
// fixed-500 store error with no backend leak, nil-store 503, unsupported
// language 200 without a store call) the seam body is byte-identical to a
// direct CodeHandler.Mount serving the same request. The success legs
// additionally pin the kind-specific truth: partial-derived summaries with
// a hybrid basis.
func TestMountCodeFlowPdgSummaryMatchesDirectMountByteParity(t *testing.T) {
	t.Parallel()

	storeErr := errors.New("pdg-summary parity probe: backend exploded")
	cases := []pdgSummaryParityCase{
		{
			name:    "success/envelope",
			profile: ProfileLocalAuthoritative,
			body:    pdgSummaryMountBody,
			accept:  querycontract.EnvelopeMIMEType,
			store:   func() *fakeCodeFlowStore { return &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()} },
		},
		{
			name:    "success/plain",
			profile: ProfileLocalAuthoritative,
			body:    pdgSummaryMountBody,
			store:   func() *fakeCodeFlowStore { return &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()} },
		},
		{
			name:    "store-error/envelope",
			profile: ProfileLocalAuthoritative,
			body:    pdgSummaryMountBody,
			accept:  querycontract.EnvelopeMIMEType,
			store:   func() *fakeCodeFlowStore { return &fakeCodeFlowStore{err: storeErr} },
		},
		{
			name:    "nil-store/envelope",
			profile: ProfileLocalAuthoritative,
			body:    pdgSummaryMountBody,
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
			want := serveMountedRequest(t, wantMux, "/api/v0/code/flow/pdg-summary", tc.body, tc.accept)

			gotMux := mountPdgSummaryOnly(t, CodeFlowDeps{CodeFlow: gotStore, Profile: tc.profile})
			got := serveMountedRequest(t, gotMux, "/api/v0/code/flow/pdg-summary", tc.body, tc.accept)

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
					t.Errorf("truth basis = %#v, want hybrid (pdg summaries are partial-derived)", env.Truth)
				}
				data, ok := env.Data.(map[string]any)
				if !ok {
					t.Fatalf("env.Data type = %T, want map[string]any", env.Data)
				}
				summaries, ok := data["summaries"].([]any)
				if !ok || len(summaries) == 0 {
					t.Fatalf("data.summaries = %v, want the pdg projection key", data["summaries"])
				}
				first, ok := summaries[0].(map[string]any)
				if !ok || first["fact_label"] != "partial_derived_summary" {
					t.Errorf("first summary = %v, want fact_label partial_derived_summary", summaries[0])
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

// TestMountCodeFlowPdgSummaryForwardsGraphAndContentReaders pins the reader
// forwarding the byte-parity legs above cannot see: every parity case wires
// Neo4j/Content nil on both sides, and the canonical "repo-1" selector
// short-circuits before touching either reader, so dropping Neo4j or Content
// from the mount's CodeHandler construction would stay green. These two legs
// send the non-canonical "payments" alias through fakes that resolve it to
// repository:r_payments, one leg through the graph reader only (Content nil)
// and one through the content reader only (Neo4j nil). Dropping the matching
// forwarded field turns its leg from 200 into a selector failure, and the
// recorded store filter proves the alias actually resolved.
func TestMountCodeFlowPdgSummaryForwardsGraphAndContentReaders(t *testing.T) {
	t.Parallel()

	const aliasBody = `{"repo_id":"payments","language":"go","symbol":"handle","limit":5}`

	t.Run("graph", func(t *testing.T) {
		t.Parallel()

		store := &fakeCodeFlowStore{model: codeFlowAdmissionFixtureModel()}
		mux := mountPdgSummaryOnly(t, CodeFlowDeps{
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

		rec := serveMountedRequest(t, mux, "/api/v0/code/flow/pdg-summary", aliasBody, querycontract.EnvelopeMIMEType)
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
		mux := mountPdgSummaryOnly(t, CodeFlowDeps{
			CodeFlow: store,
			Content: content.FakePortContentStore{
				Repositories: []querycontract.RepositoryCatalogEntry{
					{ID: "repository:r_payments", Name: "payments", RepoSlug: "acme/payments", LocalPath: "/src/payments"},
				},
			},
			Profile: ProfileLocalAuthoritative,
		})

		rec := serveMountedRequest(t, mux, "/api/v0/code/flow/pdg-summary", aliasBody, querycontract.EnvelopeMIMEType)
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
