// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/codeprovenance"
	"github.com/eshu-hq/eshu/go/internal/query/codedivergence"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
)

// Divergence mount seam tests (upstream seams for eshu-hq/eshu-api#380
// findings, #381 investigate, #382 report; Refs eshu#9669):
// CodeDivergenceDeps plus the three MountCodeDivergence* funcs must be pure
// routing seams over the shared CodeHandler, one route each. The 200 bodies
// reuse the divergence handler fakes; the wrapper-bypass positive proves
// the seam forwards Neo4j into the graph depth. Production has no
// divergence support (ProductionMax nil), so empty-profile legs pin
// parity-with-direct 501s while lightweight legs pin 200 passthrough.

const (
	divergenceFindingsMountBody    = `{"repo_id":"repo-x","kind":"exact"}`
	divergenceInvestigateMountBody = `{"repo_id":"repo-x","kind":"exact","fingerprint":"fp-fixture"}`
	divergenceReportMountBody      = `{"repo_id":"repo-x"}`
)

// mountDivergenceOnly mounts one divergence seam and fails on a mount
// error, so each test starts from a successfully mounted mux.
func mountDivergenceOnly(t *testing.T, mount func(*http.ServeMux, CodeDivergenceDeps) error, deps CodeDivergenceDeps) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := mount(mux, deps); err != nil {
		t.Fatalf("mount() error = %v", err)
	}
	return mux
}

// errDivergenceStore fails every divergenceStore read with err and counts
// calls, pinning the fixed 500s and the no-read-before-validation contract.
type errDivergenceStore struct {
	content.FakePortContentStore
	err   error
	calls int
}

func (s *errDivergenceStore) DivergenceGroupStats(context.Context, string, codedivergence.Kind, int) ([]codedivergence.GroupStat, error) {
	s.calls++
	return nil, s.err
}

func (s *errDivergenceStore) DivergenceMembers(context.Context, string, codedivergence.Kind, []string) (map[string][]codedivergence.Member, error) {
	s.calls++
	return nil, s.err
}

func (s *errDivergenceStore) DivergenceMembersByEntityID(context.Context, string, []string) (map[string]codedivergence.Member, error) {
	s.calls++
	return nil, s.err
}

func (s *errDivergenceStore) DriftedFindingStats(context.Context, string) ([]codedivergence.GroupStat, error) {
	s.calls++
	return nil, s.err
}

func (s *errDivergenceStore) DriftedFindingRows(context.Context, string, []string) (map[string]codedivergence.DriftedRow, error) {
	s.calls++
	return nil, s.err
}

// aliasDivergenceStore serves the exact fixture while recording the repo
// the stat read binds, proving the "payments" alias resolved to
// repository:r_payments through the forwarded reader.
type aliasDivergenceStore struct {
	content.FakePortContentStore
	lastRepo string
}

func (s *aliasDivergenceStore) DivergenceGroupStats(_ context.Context, repo string, _ codedivergence.Kind, _ int) ([]codedivergence.GroupStat, error) {
	s.lastRepo = repo
	return []codedivergence.GroupStat{{Fingerprint: "fp-alias", Members: 2, Tokens: 210}}, nil
}

func (s *aliasDivergenceStore) DivergenceMembers(_ context.Context, _ string, _ codedivergence.Kind, fps []string) (map[string][]codedivergence.Member, error) {
	out := map[string][]codedivergence.Member{}
	for _, fp := range fps {
		out[fp] = []codedivergence.Member{
			{EntityID: "e1", EntityName: "cloneStringMap", EntityType: "Function", RelativePath: "a/maps.go", Language: "go", StartLine: 10, EndLine: 60, TokenCount: 210},
			{EntityID: "e2", EntityName: "cloneStringMap", EntityType: "Function", RelativePath: "b/maps.go", Language: "go", StartLine: 12, EndLine: 62, TokenCount: 210},
		}
	}
	return out, nil
}

func (s *aliasDivergenceStore) DivergenceMembersByEntityID(context.Context, string, []string) (map[string]codedivergence.Member, error) {
	return map[string]codedivergence.Member{}, nil
}

func (s *aliasDivergenceStore) DriftedFindingStats(context.Context, string) ([]codedivergence.GroupStat, error) {
	return nil, nil
}

func (s *aliasDivergenceStore) DriftedFindingRows(context.Context, string, []string) (map[string]codedivergence.DriftedRow, error) {
	return map[string]codedivergence.DriftedRow{}, nil
}

// divergenceMountCase is one seam registration entry: mount func, route,
// and a body serving 200 on the fixture store.
type divergenceMountCase struct {
	name  string
	mount func(*http.ServeMux, CodeDivergenceDeps) error
	route string
	body  string
}

func divergenceMountCases() []divergenceMountCase {
	return []divergenceMountCase{
		{"findings", MountCodeDivergenceFindings, "/api/v0/code/divergence/findings", divergenceFindingsMountBody},
		{"investigate", MountCodeDivergenceInvestigate, "/api/v0/code/divergence/investigate", divergenceInvestigateMountBody},
		{"report", MountCodeDivergenceReport, "/api/v0/code/divergence/report", divergenceReportMountBody},
	}
}

// TestMountCodeDivergenceRegistersOnlyItsRoute proves each seam mounts
// exactly one route: its own serves 200 while the other divergence routes
// and foreign code routes stay unregistered (404).
func TestMountCodeDivergenceRegistersOnlyItsRoute(t *testing.T) {
	t.Parallel()

	for _, tc := range divergenceMountCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := mountDivergenceOnly(t, tc.mount, CodeDivergenceDeps{Content: fakeDivergenceStore{}, Profile: ProfileLocalAuthoritative})
			rec := serveMountedRequest(t, mux, tc.route, tc.body, querycontract.EnvelopeMIMEType)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s status = %d, want 200; body = %s", tc.route, rec.Code, rec.Body.String())
			}
			for _, other := range []string{"/api/v0/code/divergence/findings", "/api/v0/code/divergence/investigate", "/api/v0/code/divergence/report", "/api/v0/code/flow/cfg-summary"} {
				if other == tc.route {
					continue
				}
				if otherRec := serveMountedRequest(t, mux, other, tc.body, querycontract.EnvelopeMIMEType); otherRec.Code != http.StatusNotFound {
					t.Errorf("%s status = %d, want 404 (seam must not register it); body = %s", other, otherRec.Code, otherRec.Body.String())
				}
			}
		})
	}
}

// TestMountCodeDivergenceNilMuxRegistersNothing proves a nil mux is a
// mount error for all three seams, so callers cannot silently run routeless.
func TestMountCodeDivergenceNilMuxRegistersNothing(t *testing.T) {
	t.Parallel()

	deps := CodeDivergenceDeps{Content: fakeDivergenceStore{}, Profile: ProfileLocalAuthoritative}
	if err := MountCodeDivergenceFindings(nil, deps); err == nil {
		t.Error("MountCodeDivergenceFindings(nil, _) = nil, want a non-nil error")
	}
	if err := MountCodeDivergenceInvestigate(nil, deps); err == nil {
		t.Error("MountCodeDivergenceInvestigate(nil, _) = nil, want a non-nil error")
	}
	if err := MountCodeDivergenceReport(nil, deps); err == nil {
		t.Error("MountCodeDivergenceReport(nil, _) = nil, want a non-nil error")
	}
}

// TestMountCodeDivergenceEmptyProfileDefaultsToProduction proves the mount
// defaults an empty Profile to production: production has no divergence
// support (ProductionMax nil), so the seam answers 501 byte-identical to a
// direct mount explicitly built with the production profile. Comparing
// against an empty-profile direct mount would bake the raw "" into the
// 501 envelope's profiles.current; the production-built direct mount is
// the oracle for the default the seam applies.
func TestMountCodeDivergenceEmptyProfileDefaultsToProduction(t *testing.T) {
	t.Parallel()

	for _, tc := range divergenceMountCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			wantMux := http.NewServeMux()
			(&CodeHandler{Content: fakeDivergenceStore{}, Profile: ProfileProduction}).Mount(wantMux)
			want := serveMountedRequest(t, wantMux, tc.route, tc.body, querycontract.EnvelopeMIMEType)
			if want.Code != http.StatusNotImplemented {
				t.Fatalf("direct production status = %d, want 501; body = %s", want.Code, want.Body.String())
			}
			got := serveMountedRequest(t, mountDivergenceOnly(t, tc.mount, CodeDivergenceDeps{Content: fakeDivergenceStore{}}), tc.route, tc.body, querycontract.EnvelopeMIMEType)
			if got.Code != want.Code || got.Body.String() != want.Body.String() {
				t.Errorf("seam differs from direct: status %d vs %d; seam body = %s", got.Code, want.Code, got.Body.String())
			}
		})
	}
}

// TestMountCodeDivergenceNonEmptyProfilePassesThrough proves the mount
// leaves a non-empty Profile alone: local_lightweight supports divergence,
// so it serves 200 byte-identical to direct — while empty above answers
// 501, so the value reached the handler untouched, not defaulted.
func TestMountCodeDivergenceNonEmptyProfilePassesThrough(t *testing.T) {
	t.Parallel()

	for _, tc := range divergenceMountCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			wantMux := http.NewServeMux()
			(&CodeHandler{Content: fakeDivergenceStore{}, Profile: querycontract.ProfileLocalLightweight}).Mount(wantMux)
			want := serveMountedRequest(t, wantMux, tc.route, tc.body, querycontract.EnvelopeMIMEType)
			if want.Code != http.StatusOK {
				t.Fatalf("direct lightweight status = %d, want 200; body = %s", want.Code, want.Body.String())
			}
			got := serveMountedRequest(t, mountDivergenceOnly(t, tc.mount, CodeDivergenceDeps{Content: fakeDivergenceStore{}, Profile: querycontract.ProfileLocalLightweight}), tc.route, tc.body, querycontract.EnvelopeMIMEType)
			if got.Code != want.Code || got.Body.String() != want.Body.String() {
				t.Errorf("seam differs from direct: status %d vs %d; seam body = %s", got.Code, want.Code, got.Body.String())
			}
		})
	}
}

// divergenceParityCase compares one seam mount against a direct
// CodeHandler.Mount serving the same request.
type divergenceParityCase struct {
	name    string
	backend GraphBackend
	route   string
	body    string
	accept  string
	store   func() ContentStore
	graph   func() GraphQuery
	code    int
	want    string
	notWant string
}

// TestMountCodeDivergenceMatchesDirectMountByteParity proves each seam is a
// pure routing seam: for every wire shape (200 envelope, 200 plain,
// fixed-500 store error with no backend leak, nil-store 503,
// non-divergenceStore 503 fail-closed, validation 400 with no store read,
// wrapper-positive depth through Neo4j) the seam body is byte-identical to
// a direct CodeHandler.Mount serving the same request.
func TestMountCodeDivergenceMatchesDirectMountByteParity(t *testing.T) {
	t.Parallel()

	storeErr := errors.New("divergence parity probe: backend exploded")
	mountFor := map[string]func(*http.ServeMux, CodeDivergenceDeps) error{
		"/api/v0/code/divergence/findings":    MountCodeDivergenceFindings,
		"/api/v0/code/divergence/investigate": MountCodeDivergenceInvestigate,
		"/api/v0/code/divergence/report":      MountCodeDivergenceReport,
	}
	plain := func() ContentStore { return fakeDivergenceStore{} }
	broken := func() ContentStore { return &errDivergenceStore{err: storeErr} }
	unread := func() ContentStore { return &errDivergenceStore{} }
	foreign := func() ContentStore { return content.FakePortContentStore{} }
	wrapperGraph := func() GraphQuery {
		return fakeGraphReader{run: positiveWrapperGraph(string(codeprovenance.MethodDeclared), 0.9).run}
	}
	const (
		findings    = "/api/v0/code/divergence/findings"
		investigate = "/api/v0/code/divergence/investigate"
		report      = "/api/v0/code/divergence/report"
		env         = querycontract.EnvelopeMIMEType
	)
	cases := []divergenceParityCase{
		{name: "findings/success/envelope", route: findings, body: divergenceFindingsMountBody, accept: env, store: plain, code: http.StatusOK, want: `"findings"`},
		{name: "findings/success/plain", route: findings, body: divergenceFindingsMountBody, store: plain, code: http.StatusOK, want: `"findings"`},
		{name: "findings/store-error/envelope", route: findings, body: divergenceFindingsMountBody, accept: env, store: broken, code: http.StatusInternalServerError, want: "divergence findings read failed", notWant: "backend exploded"},
		{name: "findings/nil-store/envelope", route: findings, body: divergenceFindingsMountBody, accept: env, code: http.StatusServiceUnavailable, want: "divergence findings content index is unavailable"},
		{name: "findings/non-divergence-store/envelope", route: findings, body: divergenceFindingsMountBody, accept: env, store: foreign, code: http.StatusServiceUnavailable, want: "divergence findings content index is unavailable"},
		{name: "findings/validation/envelope", route: findings, body: `{"repo_id":"repo-x","kind":"nope"}`, accept: env, store: unread, code: http.StatusBadRequest},
		{name: "findings/wrapper-positive/envelope", route: findings, body: `{"repo_id":"repo-x","kind":"wrapper_bypass"}`, accept: env, store: func() ContentStore {
			return wrapperFixtureStore{membersByID: positiveWrapperMembers()}
		}, graph: wrapperGraph, code: http.StatusOK, want: "target-t"},
		{name: "findings/wrapper-positive/nornicdb", backend: GraphBackendNornicDB, route: findings, body: `{"repo_id":"repo-x","kind":"wrapper_bypass"}`, accept: env, store: func() ContentStore {
			return wrapperFixtureStore{membersByID: positiveWrapperMembers()}
		}, graph: wrapperGraph, code: http.StatusOK, want: "target-t"},
		{name: "investigate/success/envelope", route: investigate, body: divergenceInvestigateMountBody, accept: env, store: plain, code: http.StatusOK, want: `"finding"`},
		{name: "investigate/success/plain", route: investigate, body: divergenceInvestigateMountBody, store: plain, code: http.StatusOK, want: `"finding"`},
		{name: "investigate/store-error/envelope", route: investigate, body: divergenceInvestigateMountBody, accept: env, store: broken, code: http.StatusInternalServerError, want: "divergence finding members read failed", notWant: "backend exploded"},
		{name: "investigate/nil-store/envelope", route: investigate, body: divergenceInvestigateMountBody, accept: env, code: http.StatusServiceUnavailable, want: "divergence findings content index is unavailable"},
		{name: "investigate/non-divergence-store/envelope", route: investigate, body: divergenceInvestigateMountBody, accept: env, store: foreign, code: http.StatusServiceUnavailable, want: "divergence findings content index is unavailable"},
		{name: "investigate/unknown-fingerprint/envelope", route: investigate, body: `{"repo_id":"repo-x","kind":"exact","fingerprint":"nope"}`, accept: env, store: plain, code: http.StatusNotFound, want: "divergence finding not found"},
		{name: "investigate/validation/envelope", route: investigate, body: `{"repo_id":"repo-x","kind":"exact"}`, accept: env, store: unread, code: http.StatusBadRequest},
		{name: "report/success/envelope", route: report, body: divergenceReportMountBody, accept: env, store: plain, code: http.StatusOK, want: `"counts"`},
		{name: "report/success/plain", route: report, body: divergenceReportMountBody, store: plain, code: http.StatusOK, want: `"counts"`},
		{name: "report/store-error/envelope", route: report, body: divergenceReportMountBody, accept: env, store: broken, code: http.StatusInternalServerError, want: "divergence report read failed", notWant: "backend exploded"},
		{name: "report/nil-store/envelope", route: report, body: divergenceReportMountBody, accept: env, code: http.StatusServiceUnavailable, want: "divergence findings content index is unavailable"},
		{name: "report/non-divergence-store/envelope", route: report, body: divergenceReportMountBody, accept: env, store: foreign, code: http.StatusServiceUnavailable, want: "divergence findings content index is unavailable"},
		{name: "report/validation/envelope", route: report, body: `{}`, accept: env, store: unread, code: http.StatusBadRequest},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var wantStore, gotStore ContentStore
			var wantGraph, gotGraph GraphQuery
			if tc.store != nil {
				wantStore, gotStore = tc.store(), tc.store()
			}
			if tc.graph != nil {
				wantGraph, gotGraph = tc.graph(), tc.graph()
			}
			wantMux := http.NewServeMux()
			(&CodeHandler{GraphBackend: tc.backend, Content: wantStore, Neo4j: wantGraph, Profile: ProfileLocalAuthoritative}).Mount(wantMux)
			want := serveMountedRequest(t, wantMux, tc.route, tc.body, tc.accept)
			gotMux := mountDivergenceOnly(t, mountFor[tc.route], CodeDivergenceDeps{GraphBackend: tc.backend, Content: gotStore, Neo4j: gotGraph, Profile: ProfileLocalAuthoritative})
			got := serveMountedRequest(t, gotMux, tc.route, tc.body, tc.accept)
			if want.Code != got.Code {
				t.Fatalf("status differs: direct = %d, seam = %d; seam body = %s", want.Code, got.Code, got.Body.String())
			}
			if want.Body.String() != got.Body.String() {
				t.Errorf("body differs:\n direct %s\n seam   %s", want.Body.String(), got.Body.String())
			}
			if got.Code != tc.code {
				t.Fatalf("status = %d, want %d; body = %s", got.Code, tc.code, got.Body.String())
			}
			if tc.want != "" && !strings.Contains(got.Body.String(), tc.want) {
				t.Errorf("body = %s, want it to contain %q", got.Body.String(), tc.want)
			}
			if tc.notWant != "" && strings.Contains(got.Body.String(), tc.notWant) {
				t.Errorf("body leaks %q: %s", tc.notWant, got.Body.String())
			}
			if strings.HasSuffix(tc.name, "/validation/envelope") {
				if fs, ok := gotStore.(*errDivergenceStore); ok && fs.calls != 0 {
					t.Errorf("seam store calls = %d, want no store read before validation", fs.calls)
				}
			}
		})
	}
}

// paymentsGraphReader resolves the "payments" alias to repository:r_payments
// and nothing else, mirroring the pdg-summary forwarding fixture.
func paymentsGraphReader() GraphQuery {
	return fakeGraphReader{run: func(_ context.Context, _ string, params map[string]any) ([]map[string]any, error) {
		if params["repo_selector"] != "payments" {
			return nil, nil
		}
		return []map[string]any{{"id": "repository:r_payments", "name": "payments", "match_basis": "name"}}, nil
	}}
}

// TestMountCodeDivergenceForwardsGraphAndContentReaders pins the reader
// forwarding the parity legs cannot see: every parity case wires Neo4j nil
// and the canonical "repo-x" selector short-circuits before touching either
// reader, so dropping Neo4j or Content from the mount's CodeHandler
// construction would stay green. The "payments" alias resolves to
// repository:r_payments through the graph reader on one leg (Content
// repo-less) and through the content reader on the other (Neo4j nil);
// dropping the matching field turns its leg from 200 into a selector
// failure, and the recorded store filter proves the alias resolved. The
// wrapper-positive parity leg covers the same Neo4j field one level deeper,
// inside the wrapper depth track.
func TestMountCodeDivergenceForwardsGraphAndContentReaders(t *testing.T) {
	t.Parallel()

	const (
		aliasBody = `{"repo_id":"payments","kind":"exact"}`
		route     = "/api/v0/code/divergence/findings"
		resolved  = "repository:r_payments"
	)

	t.Run("graph", func(t *testing.T) {
		t.Parallel()
		store := &aliasDivergenceStore{}
		mux := mountDivergenceOnly(t, MountCodeDivergenceFindings, CodeDivergenceDeps{Content: store, Neo4j: paymentsGraphReader(), Profile: ProfileLocalAuthoritative})
		if rec := serveMountedRequest(t, mux, route, aliasBody, querycontract.EnvelopeMIMEType); rec.Code != http.StatusOK {
			t.Fatalf("graph-leg status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		if store.lastRepo != resolved {
			t.Fatalf("graph-leg store filter repo = %q, want %q (alias must resolve through the forwarded graph reader)", store.lastRepo, resolved)
		}
		dropped := mountDivergenceOnly(t, MountCodeDivergenceFindings, CodeDivergenceDeps{Content: &aliasDivergenceStore{}, Profile: ProfileLocalAuthoritative})
		if rec := serveMountedRequest(t, dropped, route, aliasBody, querycontract.EnvelopeMIMEType); rec.Code == http.StatusOK {
			t.Error("dropped-Neo4j leg status = 200, want a selector failure (graph reader must be forwarded)")
		}
	})

	t.Run("content", func(t *testing.T) {
		t.Parallel()
		store := &aliasDivergenceStore{
			FakePortContentStore: content.FakePortContentStore{
				Repositories: []querycontract.RepositoryCatalogEntry{
					{ID: "repository:r_payments", Name: "payments", RepoSlug: "acme/payments", LocalPath: "/src/payments"},
				},
			},
		}
		mux := mountDivergenceOnly(t, MountCodeDivergenceFindings, CodeDivergenceDeps{Content: store, Profile: ProfileLocalAuthoritative})
		if rec := serveMountedRequest(t, mux, route, aliasBody, querycontract.EnvelopeMIMEType); rec.Code != http.StatusOK {
			t.Fatalf("content-leg status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		if store.lastRepo != resolved {
			t.Fatalf("content-leg store filter repo = %q, want %q (alias must resolve through the forwarded content reader)", store.lastRepo, resolved)
		}
	})
}

// capturingDivergenceGraph records every Cypher string the handler
// issues and delegates answers to the wrapped fixture, so the
// backend-forwarding leg can compare issued dialect text.
type capturingDivergenceGraph struct {
	inner   GraphQuery
	cyphers []string
}

func (g *capturingDivergenceGraph) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	g.cyphers = append(g.cyphers, cypher)
	return g.inner.Run(ctx, cypher, params)
}

func (g *capturingDivergenceGraph) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	g.cyphers = append(g.cyphers, cypher)
	return g.inner.RunSingle(ctx, cypher, params)
}

// TestMountCodeDivergenceFindingsForwardsGraphBackend pins
// GraphBackend forwarding dialect-disciminatingly: byte parity
// cannot see it (the wrapper fake answers both dialects with the
// same rows), so this leg captures the issued Cypher. On the
// NornicDB backend the wrapper anchor must be the node-pattern
// form (target:Function {uid: ...}); on Neo4j it must be the
// multi-label anchor. A seam that dropped GraphBackend would
// issue the Neo4j text on both legs and fail the first assertion.
func TestMountCodeDivergenceFindingsForwardsGraphBackend(t *testing.T) {
	t.Parallel()

	const body = `{"repo_id":"repo-x","kind":"wrapper_bypass"}`
	serve := func(t *testing.T, backend GraphBackend) []string {
		t.Helper()
		graph := &capturingDivergenceGraph{inner: fakeGraphReader{run: positiveWrapperGraph(string(codeprovenance.MethodDeclared), 0.9).run}}
		mux := mountDivergenceOnly(t, MountCodeDivergenceFindings, CodeDivergenceDeps{
			GraphBackend: backend,
			Content:      wrapperFixtureStore{membersByID: positiveWrapperMembers()},
			Neo4j:        graph,
			Profile:      ProfileLocalAuthoritative,
		})
		rec := serveMountedRequest(t, mux, "/api/v0/code/divergence/findings", body, querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusOK {
			t.Fatalf("backend %q status = %d, want 200; body = %s", backend, rec.Code, rec.Body.String())
		}
		return graph.cyphers
	}

	nornic := serve(t, GraphBackendNornicDB)
	neo4j := serve(t, GraphBackendNeo4j)

	if len(nornic) == 0 {
		t.Fatal("nornicdb leg issued no Cypher; the wrapper depth track was not exercised")
	}
	joinedNornic := strings.Join(nornic, "\n")
	if !strings.Contains(joinedNornic, "(target:Function {uid:") {
		t.Fatalf("nornicdb leg Cypher = %q, want the NornicDB node-pattern anchor (target:Function {uid: ...})", joinedNornic)
	}
	if joinedNeo4j := strings.Join(neo4j, "\n"); strings.Contains(joinedNeo4j, "(target:Function {uid:") {
		t.Fatalf("neo4j leg Cypher = %q, must not contain the NornicDB single-label anchor", joinedNeo4j)
	}
	if joinedNornic == strings.Join(neo4j, "\n") {
		t.Fatalf("issued Cypher is backend-identical %q; GraphBackend is not reaching the handler", joinedNornic)
	}
}
