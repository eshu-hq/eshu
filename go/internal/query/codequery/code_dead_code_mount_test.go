// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/codeshaping"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
)

// Dead-code mount seam tests (eshu-hq/eshu-api#377, #378, #379; Refs
// eshu#9669): CodeDeadCodeDeps plus MountCodeDeadCode,
// MountCodeDeadCodeCrossRepo, and MountCodeDeadCodeInvestigate must be pure
// routing seams over the shared CodeHandler, one route each. The three
// routes build their deadcode Analyzer from the handler's Content, Neo4j,
// and profile (analyzer.go deadAnalyzer), and the candidate row reader
// type-asserts Content to deadCodeCandidateContentStore before falling back
// to the graph, so the seam forwards exactly Content, Neo4j, and Profile.

// deadCodeMountBody serves 200 through the dead-code and investigate seams:
// the shared deadCodeGrantContentStore answers the Function candidate scan
// with granted rows, the same shape the grant tests drive.
const deadCodeMountBody = `{"language":"go"}`

// deadCodeMountCrossRepoBody is the cross-repo variant: cross-repo requires
// a producer repo_id, and the granted id passes the selector through for an
// unscoped caller (canonical ids need no catalog lookup).
var deadCodeMountCrossRepoBody = `{"repo_id":"` + codeGrantGrantedRepo + `","language":"go"}`

// deadCodeMountErrStore is the seam-test error double: it embeds the grant
// store so the wide ContentStore surface stays satisfied and overrides only
// the candidate scan with an injected error.
type deadCodeMountErrStore struct {
	deadCodeGrantContentStore
	err error
}

func (s *deadCodeMountErrStore) DeadCodeCandidateRows(
	_ context.Context,
	_ codeshaping.DeadCodeCandidateQuery,
) ([]map[string]any, error) {
	return nil, s.err
}

func mountDeadCodeOnly(t *testing.T, deps CodeDeadCodeDeps) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := MountCodeDeadCode(mux, deps); err != nil {
		t.Fatalf("MountCodeDeadCode() error = %v", err)
	}
	return mux
}

func mountCrossRepoDeadCodeOnly(t *testing.T, deps CodeDeadCodeDeps) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := MountCodeDeadCodeCrossRepo(mux, deps); err != nil {
		t.Fatalf("MountCodeDeadCodeCrossRepo() error = %v", err)
	}
	return mux
}

func mountDeadCodeInvestigateOnly(t *testing.T, deps CodeDeadCodeDeps) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := MountCodeDeadCodeInvestigate(mux, deps); err != nil {
		t.Fatalf("MountCodeDeadCodeInvestigate() error = %v", err)
	}
	return mux
}

func decodeDeadCodeEnvelope(t *testing.T, rec *httptest.ResponseRecorder) ResponseEnvelope {
	t.Helper()
	var env ResponseEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("json.Unmarshal() error = %v; body = %s", err, rec.Body.String())
	}
	return env
}

// TestMountCodeDeadCodeRegistersOnlyItsRoute proves each seam mounts exactly
// one route: its own path serves 200 while the other two dead-code routes
// stay unregistered (404) on the same mux.
func TestMountCodeDeadCodeRegistersOnlyItsRoute(t *testing.T) {
	t.Parallel()

	deps := func() CodeDeadCodeDeps {
		return CodeDeadCodeDeps{Content: &deadCodeGrantContentStore{}, Profile: ProfileLocalAuthoritative}
	}

	t.Run("dead-code", func(t *testing.T) {
		t.Parallel()
		mux := mountDeadCodeOnly(t, deps())
		rec := serveMountedRequest(t, mux, "/api/v0/code/dead-code", deadCodeMountBody, querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusOK {
			t.Fatalf("dead-code status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		for _, other := range []string{
			"/api/v0/code/dead-code/cross-repo",
			"/api/v0/code/dead-code/investigate",
		} {
			otherRec := serveMountedRequest(t, mux, other, deadCodeMountBody, querycontract.EnvelopeMIMEType)
			if otherRec.Code != http.StatusNotFound {
				t.Errorf("%s status = %d, want 404 (seam must not register it); body = %s", other, otherRec.Code, otherRec.Body.String())
			}
		}
	})

	t.Run("cross-repo", func(t *testing.T) {
		t.Parallel()
		mux := mountCrossRepoDeadCodeOnly(t, deps())
		rec := serveMountedRequest(t, mux, "/api/v0/code/dead-code/cross-repo", deadCodeMountCrossRepoBody, querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusOK {
			t.Fatalf("cross-repo status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		for _, other := range []string{
			"/api/v0/code/dead-code",
			"/api/v0/code/dead-code/investigate",
		} {
			otherRec := serveMountedRequest(t, mux, other, deadCodeMountCrossRepoBody, querycontract.EnvelopeMIMEType)
			if otherRec.Code != http.StatusNotFound {
				t.Errorf("%s status = %d, want 404 (seam must not register it); body = %s", other, otherRec.Code, otherRec.Body.String())
			}
		}
	})

	t.Run("investigate", func(t *testing.T) {
		t.Parallel()
		mux := mountDeadCodeInvestigateOnly(t, deps())
		rec := serveMountedRequest(t, mux, "/api/v0/code/dead-code/investigate", deadCodeMountBody, querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusOK {
			t.Fatalf("investigate status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		for _, other := range []string{
			"/api/v0/code/dead-code",
			"/api/v0/code/dead-code/cross-repo",
		} {
			otherRec := serveMountedRequest(t, mux, other, deadCodeMountBody, querycontract.EnvelopeMIMEType)
			if otherRec.Code != http.StatusNotFound {
				t.Errorf("%s status = %d, want 404 (seam must not register it); body = %s", other, otherRec.Code, otherRec.Body.String())
			}
		}
	})
}

// TestMountCodeDeadCodeNilMuxRegistersNothing proves a nil mux is a mount
// error for all three seams, so callers cannot silently run with no route
// registered.
func TestMountCodeDeadCodeNilMuxRegistersNothing(t *testing.T) {
	t.Parallel()

	deps := CodeDeadCodeDeps{Content: &deadCodeGrantContentStore{}, Profile: ProfileLocalAuthoritative}
	if err := MountCodeDeadCode(nil, deps); err == nil {
		t.Error("MountCodeDeadCode(nil, _) = nil, want a non-nil error")
	}
	if err := MountCodeDeadCodeCrossRepo(nil, deps); err == nil {
		t.Error("MountCodeDeadCodeCrossRepo(nil, _) = nil, want a non-nil error")
	}
	if err := MountCodeDeadCodeInvestigate(nil, deps); err == nil {
		t.Error("MountCodeDeadCodeInvestigate(nil, _) = nil, want a non-nil error")
	}
}

// TestMountCodeDeadCodeEmptyProfileServes200Not501 proves all three mounts
// default an empty Profile to production: the requests serve 200 instead of
// failing the profile gate.
func TestMountCodeDeadCodeEmptyProfileServes200Not501(t *testing.T) {
	t.Parallel()

	deadMux := mountDeadCodeOnly(t, CodeDeadCodeDeps{Content: &deadCodeGrantContentStore{}})
	deadRec := serveMountedRequest(t, deadMux, "/api/v0/code/dead-code", deadCodeMountBody, querycontract.EnvelopeMIMEType)
	if deadRec.Code != http.StatusOK {
		t.Fatalf("empty-profile dead-code status = %d, want 200; body = %s", deadRec.Code, deadRec.Body.String())
	}
	if env := decodeDeadCodeEnvelope(t, deadRec); env.Truth == nil || env.Truth.Profile != ProfileProduction {
		t.Errorf("empty-profile dead-code truth profile = %#v, want %q", env.Truth, ProfileProduction)
	}

	crossMux := mountCrossRepoDeadCodeOnly(t, CodeDeadCodeDeps{Content: &deadCodeGrantContentStore{}})
	crossRec := serveMountedRequest(t, crossMux, "/api/v0/code/dead-code/cross-repo", deadCodeMountCrossRepoBody, querycontract.EnvelopeMIMEType)
	if crossRec.Code != http.StatusOK {
		t.Fatalf("empty-profile cross-repo status = %d, want 200; body = %s", crossRec.Code, crossRec.Body.String())
	}
	if env := decodeDeadCodeEnvelope(t, crossRec); env.Truth == nil || env.Truth.Profile != ProfileProduction {
		t.Errorf("empty-profile cross-repo truth profile = %#v, want %q", env.Truth, ProfileProduction)
	}

	invMux := mountDeadCodeInvestigateOnly(t, CodeDeadCodeDeps{Content: &deadCodeGrantContentStore{}})
	invRec := serveMountedRequest(t, invMux, "/api/v0/code/dead-code/investigate", deadCodeMountBody, querycontract.EnvelopeMIMEType)
	if invRec.Code != http.StatusOK {
		t.Fatalf("empty-profile investigate status = %d, want 200; body = %s", invRec.Code, invRec.Body.String())
	}
	if env := decodeDeadCodeEnvelope(t, invRec); env.Truth == nil || env.Truth.Profile != ProfileProduction {
		t.Errorf("empty-profile investigate truth profile = %#v, want %q", env.Truth, ProfileProduction)
	}
}

// TestMountCodeDeadCodeUnsupportedProfilePassesThrough proves the mounts
// leave a non-empty Profile alone: local_lightweight has no support for
// dead-code (capability matrix: unsupported), so it must still answer 501
// through the seam.
func TestMountCodeDeadCodeUnsupportedProfilePassesThrough(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		path  string
		body  string
		mount func(t *testing.T, deps CodeDeadCodeDeps) *http.ServeMux
	}{
		{"dead-code", "/api/v0/code/dead-code", deadCodeMountBody, mountDeadCodeOnly},
		{"cross-repo", "/api/v0/code/dead-code/cross-repo", deadCodeMountCrossRepoBody, mountCrossRepoDeadCodeOnly},
		{"investigate", "/api/v0/code/dead-code/investigate", deadCodeMountBody, mountDeadCodeInvestigateOnly},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := tc.mount(t, CodeDeadCodeDeps{
				Content: &deadCodeGrantContentStore{},
				Profile: querycontract.ProfileLocalLightweight,
			})
			rec := serveMountedRequest(t, mux, tc.path, tc.body, querycontract.EnvelopeMIMEType)
			if rec.Code != http.StatusNotImplemented {
				t.Fatalf("lightweight status = %d, want 501; body = %s", rec.Code, rec.Body.String())
			}
		})
	}
}

// deadCodeParityRoute is one seam mount compared byte-for-byte against a
// direct CodeHandler.Mount serving the same request.
type deadCodeParityRoute struct {
	name  string
	path  string
	body  string
	mount func(t *testing.T, deps CodeDeadCodeDeps) *http.ServeMux
}

// TestMountCodeDeadCodeMatchesDirectMountByteParity proves each seam is a
// pure routing seam: for every wire shape the seam body is byte-identical to
// a direct CodeHandler.Mount serving the same request.
func TestMountCodeDeadCodeMatchesDirectMountByteParity(t *testing.T) {
	t.Parallel()

	storeErr := errors.New("dead-code parity probe: backend exploded")
	routes := []deadCodeParityRoute{
		{"dead-code", "/api/v0/code/dead-code", deadCodeMountBody, mountDeadCodeOnly},
		{"cross-repo", "/api/v0/code/dead-code/cross-repo", deadCodeMountCrossRepoBody, mountCrossRepoDeadCodeOnly},
		{"investigate", "/api/v0/code/dead-code/investigate", deadCodeMountBody, mountDeadCodeInvestigateOnly},
	}
	cases := []struct {
		name    string
		profile QueryProfile
		accept  string
		errTube bool
	}{
		{name: "success/envelope", profile: ProfileLocalAuthoritative, accept: querycontract.EnvelopeMIMEType},
		{name: "success/plain", profile: ProfileLocalAuthoritative},
		{name: "store-error/envelope", profile: ProfileLocalAuthoritative, accept: querycontract.EnvelopeMIMEType, errTube: true},
		{name: "unsupported-profile/envelope", profile: querycontract.ProfileLocalLightweight, accept: querycontract.EnvelopeMIMEType},
	}

	for _, route := range routes {
		for _, tc := range cases {
			t.Run(route.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()

				var wantStore, gotStore ContentStore = &deadCodeGrantContentStore{}, &deadCodeGrantContentStore{}
				if tc.errTube {
					wantStore = &deadCodeMountErrStore{err: storeErr}
					gotStore = &deadCodeMountErrStore{err: storeErr}
				}

				wantMux := http.NewServeMux()
				(&CodeHandler{Content: wantStore, Profile: tc.profile}).Mount(wantMux)
				want := serveMountedRequest(t, wantMux, route.path, route.body, tc.accept)

				gotMux := route.mount(t, CodeDeadCodeDeps{Content: gotStore, Profile: tc.profile})
				got := serveMountedRequest(t, gotMux, route.path, route.body, tc.accept)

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
				case "store-error/envelope":
					if got.Code != http.StatusInternalServerError {
						t.Fatalf("status = %d, want 500; body = %s", got.Code, got.Body.String())
					}
				case "unsupported-profile/envelope":
					if got.Code != http.StatusNotImplemented {
						t.Fatalf("status = %d, want 501; body = %s", got.Code, got.Body.String())
					}
				}
			})
		}
	}
}

// TestMountCodeDeadCodeForwardsContentAndGraphReaders pins the reader
// forwarding the byte-parity legs above cannot see: every parity case wires
// Neo4j nil on both sides, and the grant store's candidate read answers
// before the graph fallback runs, so dropping Neo4j or Content from the
// mount's CodeHandler construction would stay green. The content leg sends
// the request through the content read model with Neo4j nil; the graph leg
// sends it through a bare port store (which has no DeadCodeCandidateRows,
// so the row reader falls through to the graph) with a fake graph answering
// candidate rows. Dropping the matching forwarded field turns its leg from
// 200 into a failure.
func TestMountCodeDeadCodeForwardsContentAndGraphReaders(t *testing.T) {
	t.Parallel()

	t.Run("content", func(t *testing.T) {
		t.Parallel()

		store := &deadCodeGrantContentStore{}
		mux := mountDeadCodeOnly(t, CodeDeadCodeDeps{
			Content: store,
			Profile: ProfileLocalAuthoritative,
		})

		rec := serveMountedRequest(t, mux, "/api/v0/code/dead-code", deadCodeMountBody, querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusOK {
			t.Fatalf("content-leg status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		if !store.queried {
			t.Fatal("content-leg store not queried, want the candidate scan resolved through the forwarded content reader first")
		}
	})

	t.Run("graph", func(t *testing.T) {
		t.Parallel()

		var graphCalls int
		mux := mountDeadCodeOnly(t, CodeDeadCodeDeps{
			Content: &content.FakePortContentStore{},
			Neo4j: fakeGraphReader{
				run: func(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
					graphCalls++
					return []map[string]any{
						{
							"entity_id":  "repo-1#unusedHelper",
							"name":       "unusedHelper",
							"labels":     []any{"Function"},
							"file_path":  "internal/legacy/helper.go",
							"repo_id":    "repo-1",
							"repo_name":  "repo-1",
							"language":   "go",
							"start_line": 4,
							"end_line":   9,
						},
					}, nil
				},
			},
			Profile: ProfileLocalAuthoritative,
		})

		rec := serveMountedRequest(t, mux, "/api/v0/code/dead-code", deadCodeMountBody, querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusOK {
			t.Fatalf("graph-leg status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		if graphCalls == 0 {
			t.Fatal("graph reader never called, want the candidate scan resolved through the forwarded graph reader")
		}
	})
}
