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

// relationshipsMountBody resolves through the content fallback: the counting
// graph answers no row, the grant store resolves the entity, and the grant
// builder emits the same-repository neighbour, so a 200 proves the seam
// forwarded Content and ContentRelationships, not just the route.
const relationshipsMountBody = `{"entity_id":"entity:rel-granted-helper"}`

// relationshipsMountTransitiveBody exercises the transitive CALLS gate,
// which is the only 501 the relationships route can answer: transitive
// callers stay out of the lightweight matrix.
const relationshipsMountTransitiveBody = `{"entity_id":"entity:rel-granted-helper","relationship_type":"CALLS","direction":"incoming","transitive":true}`

// mountRelationshipsOnly mounts the relationships seam under test and fails
// the test on mount error, so each test starts from a successfully mounted mux.
func mountRelationshipsOnly(t *testing.T, deps CodeRelationshipsDeps) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := MountCodeRelationships(mux, deps); err != nil {
		t.Fatalf("MountCodeRelationships() error = %v", err)
	}
	return mux
}

// relationshipsMountFixture wires the proven #5167 grant doubles: an empty
// graph (forces the content fallback), the seeded content store, and the
// neighbour-emitting builder, under the given profile.
func relationshipsMountFixture(profile QueryProfile) (CodeRelationshipsDeps, *relGrantContentStore, *relGrantContentBuilder, *relGrantCountingGraph) {
	graph := &relGrantCountingGraph{}
	store := &relGrantContentStore{entities: relGrantEntities()}
	builder := &relGrantContentBuilder{}
	deps := CodeRelationshipsDeps{
		GraphBackend:         GraphBackendNeo4j,
		Neo4j:                graph,
		Content:              store,
		Profile:              profile,
		ContentRelationships: builder,
	}
	return deps, store, builder, graph
}

// TestMountCodeRelationshipsRegistersOnlyRelationships proves the seam mounts
// exactly one route: relationships serves 200 through the content fallback
// while the sibling story route stays unregistered (404) on the same mux.
func TestMountCodeRelationshipsRegistersOnlyRelationships(t *testing.T) {
	t.Parallel()

	deps, _, builder, _ := relationshipsMountFixture(ProfileLocalAuthoritative)
	mux := mountRelationshipsOnly(t, deps)

	rec := serveMountedRequest(t, mux, "/api/v0/code/relationships", relationshipsMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("relationships status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	if builder.builtCount() != 1 {
		t.Fatalf("builder calls = %d, want 1 (200 must come through the forwarded builder)", builder.builtCount())
	}

	other := serveMountedRequest(t, mux, "/api/v0/code/relationships/story", relationshipsMountBody, querycontract.EnvelopeMIMEType)
	if other.Code != http.StatusNotFound {
		t.Errorf("story status = %d, want 404 (seam must not register it); body = %s", other.Code, other.Body.String())
	}
}

// TestMountCodeRelationshipsNilMuxRegistersNothing proves a nil mux is a
// mount error for both seams, so callers cannot silently run with no route
// registered.
func TestMountCodeRelationshipsNilMuxRegistersNothing(t *testing.T) {
	t.Parallel()

	deps, _, _, _ := relationshipsMountFixture(ProfileLocalAuthoritative)
	if err := MountCodeRelationships(nil, deps); err == nil {
		t.Error("MountCodeRelationships(nil, _) = nil, want a non-nil error")
	}
	if err := MountCodeRelationshipStory(nil, deps); err == nil {
		t.Error("MountCodeRelationshipStory(nil, _) = nil, want a non-nil error")
	}
}

// TestMountCodeRelationshipsEmptyProfileServes200Not501 proves the mount
// defaults an empty Profile to production: the fallback request serves 200
// with a production truth profile instead of failing the profile gate.
func TestMountCodeRelationshipsEmptyProfileServes200Not501(t *testing.T) {
	t.Parallel()

	deps, _, _, _ := relationshipsMountFixture("")
	mux := mountRelationshipsOnly(t, deps)

	rec := serveMountedRequest(t, mux, "/api/v0/code/relationships", relationshipsMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty-profile status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	env := decodeCodeFlowEnvelope(t, rec)
	if env.Truth == nil || env.Truth.Profile != ProfileProduction {
		t.Fatalf("truth profile = %#v, want %q (empty deps profile must default to production)", env.Truth, ProfileProduction)
	}
}

// TestMountCodeRelationshipsTransitiveUnsupportedPassesThrough proves the
// mount leaves a non-empty Profile alone: transitive CALLS under
// local_lightweight is outside the capability matrix, so it must still
// answer 501 through the seam.
func TestMountCodeRelationshipsTransitiveUnsupportedPassesThrough(t *testing.T) {
	t.Parallel()

	deps, _, _, _ := relationshipsMountFixture(querycontract.ProfileLocalLightweight)
	mux := mountRelationshipsOnly(t, deps)

	rec := serveMountedRequest(t, mux, "/api/v0/code/relationships", relationshipsMountTransitiveBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("lightweight-transitive status = %d, want 501; body = %s", rec.Code, rec.Body.String())
	}
}

// relationshipsParityCase is one byte-parity comparison between the seam mount
// and a direct CodeHandler.Mount serving the same relationships request.
type relationshipsParityCase struct {
	name    string
	profile QueryProfile
	body    string
	accept  string
	wantNil bool
}

// TestMountCodeRelationshipsMatchesDirectMountByteParity proves the seam is a
// pure routing seam: for every wire shape (fallback 200 envelope, fallback
// 200 plain, nil-builder 503, transitive-unsupported 501) the seam body is
// byte-identical to a direct CodeHandler.Mount serving the same request.
func TestMountCodeRelationshipsMatchesDirectMountByteParity(t *testing.T) {
	t.Parallel()

	cases := []relationshipsParityCase{
		{
			name:    "fallback/envelope",
			profile: ProfileLocalAuthoritative,
			body:    relationshipsMountBody,
			accept:  querycontract.EnvelopeMIMEType,
		},
		{
			name:    "fallback/plain",
			profile: ProfileLocalAuthoritative,
			body:    relationshipsMountBody,
		},
		{
			name:    "nil-builder/envelope",
			profile: ProfileLocalAuthoritative,
			body:    relationshipsMountBody,
			accept:  querycontract.EnvelopeMIMEType,
			wantNil: true,
		},
		{
			name:    "transitive-unsupported/envelope",
			profile: querycontract.ProfileLocalLightweight,
			body:    relationshipsMountTransitiveBody,
			accept:  querycontract.EnvelopeMIMEType,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			wantMux := http.NewServeMux()
			(&CodeHandler{
				GraphBackend:         GraphBackendNeo4j,
				Neo4j:                &relGrantCountingGraph{},
				Content:              &relGrantContentStore{entities: relGrantEntities()},
				Profile:              tc.profile,
				ContentRelationships: wantBuilder(tc.wantNil),
			}).Mount(wantMux)
			want := serveMountedRequest(t, wantMux, "/api/v0/code/relationships", tc.body, tc.accept)

			deps := CodeRelationshipsDeps{
				GraphBackend:         GraphBackendNeo4j,
				Neo4j:                &relGrantCountingGraph{},
				Content:              &relGrantContentStore{entities: relGrantEntities()},
				Profile:              tc.profile,
				ContentRelationships: wantBuilder(tc.wantNil),
			}
			gotMux := mountRelationshipsOnly(t, deps)
			got := serveMountedRequest(t, gotMux, "/api/v0/code/relationships", tc.body, tc.accept)

			if want.Code != got.Code {
				t.Fatalf("status differs: direct = %d, seam = %d; seam body = %s", want.Code, got.Code, got.Body.String())
			}
			if want.Body.String() != got.Body.String() {
				t.Errorf("body differs:\n direct %s\n seam   %s", want.Body.String(), got.Body.String())
			}

			switch tc.name {
			case "fallback/envelope":
				if got.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200; body = %s", got.Code, got.Body.String())
				}
				if !strings.Contains(got.Body.String(), "RelGrantedHelperNeighbour") {
					t.Errorf("body = %s, want the builder-emitted same-repository neighbour", got.Body.String())
				}
			case "fallback/plain":
				if got.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200; body = %s", got.Code, got.Body.String())
				}
			case "nil-builder/envelope":
				if got.Code != http.StatusServiceUnavailable {
					t.Fatalf("status = %d, want 503; body = %s", got.Code, got.Body.String())
				}
			case "transitive-unsupported/envelope":
				if got.Code != http.StatusNotImplemented {
					t.Fatalf("status = %d, want 501; body = %s", got.Code, got.Body.String())
				}
			}
		})
	}
}

// wantBuilder returns a true-nil builder interface for the nil-builder parity
// leg and a fresh grant builder otherwise, so each side of the comparison
// builds its own. It returns the interface type on purpose: returning a typed
// nil *relGrantContentBuilder would make h.ContentRelationships == nil false
// and panic on the nil receiver instead of taking the staying 503 path.
func wantBuilder(wantNil bool) querycontract.ContentRelationshipBuilder {
	if wantNil {
		return nil
	}
	return &relGrantContentBuilder{}
}

// errRelationshipsMountGraphExplodes is the sentinel the forwarding probe's
// graph answers every read with: it surfaces only when the seam actually
// forwards Neo4j to the handler.
var errRelationshipsMountGraphExplodes = errors.New("relationships mount probe: backend exploded")

// TestMountCodeRelationshipsForwardsGraphContentAndBuilder pins the reader
// forwarding the parity legs cannot see: every parity leg wires an empty
// graph that returns no rows, so dropping Neo4j from the mount would still
// fall through to the same fallback 200. The erroring-graph leg answers 500
// only when the seam forwards Neo4j (a dropped Neo4j would fall through to
// the builder fallback instead), and the fallback leg's builder-call count
// proves Content and ContentRelationships reach the handler together — a
// dropped Content would 404 on entity resolution and a dropped builder
// would 503.
func TestMountCodeRelationshipsForwardsGraphContentAndBuilder(t *testing.T) {
	t.Parallel()

	t.Run("graph", func(t *testing.T) {
		t.Parallel()

		store := &relGrantContentStore{entities: relGrantEntities()}
		builder := &relGrantContentBuilder{}
		mux := mountRelationshipsOnly(t, CodeRelationshipsDeps{
			GraphBackend: GraphBackendNeo4j,
			Neo4j: fakeGraphReader{
				run: func(context.Context, string, map[string]any) ([]map[string]any, error) {
					return nil, errRelationshipsMountGraphExplodes
				},
				runSingle: func(context.Context, string, map[string]any) (map[string]any, error) {
					return nil, errRelationshipsMountGraphExplodes
				},
			},
			Content:              store,
			Profile:              ProfileLocalAuthoritative,
			ContentRelationships: builder,
		})

		rec := serveMountedRequest(t, mux, "/api/v0/code/relationships", relationshipsMountBody, querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("graph-leg status = %d, want 500; body = %s", rec.Code, rec.Body.String())
		}
		if builder.builtCount() != 0 {
			t.Fatalf("builder calls = %d, want 0 (graph failure must not reach the fallback)", builder.builtCount())
		}
	})

	t.Run("content-and-builder", func(t *testing.T) {
		t.Parallel()

		deps, _, builder, _ := relationshipsMountFixture(ProfileLocalAuthoritative)
		mux := mountRelationshipsOnly(t, deps)

		rec := serveMountedRequest(t, mux, "/api/v0/code/relationships", relationshipsMountBody, querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusOK {
			t.Fatalf("fallback-leg status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		if builder.builtCount() != 1 {
			t.Fatalf("builder calls = %d, want 1 (content resolution must reach the forwarded builder)", builder.builtCount())
		}
		if !strings.Contains(rec.Body.String(), "RelGrantedHelperNeighbour") {
			t.Errorf("body = %s, want the builder-emitted neighbour", rec.Body.String())
		}
	})
}

// capturingRelationshipsGraph records every Cypher string the handler
// issues (Run and RunSingle in call order) and answers no rows, so the
// backend-forwarding leg can compare issued dialect text without a
// live graph.
type capturingRelationshipsGraph struct {
	cyphers []string
}

func (g *capturingRelationshipsGraph) Run(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
	g.cyphers = append(g.cyphers, cypher)
	return nil, nil
}

func (g *capturingRelationshipsGraph) RunSingle(_ context.Context, cypher string, _ map[string]any) (map[string]any, error) {
	g.cyphers = append(g.cyphers, cypher)
	return nil, nil
}

// TestMountCodeRelationshipsForwardsGraphBackend pins GraphBackend
// forwarding, which status/body parity cannot see: every other leg wires
// Neo4j (or empty, which resolves to Neo4j), so a seam that dropped the
// field would stay green. With GraphBackendNornicDB the handler must take
// the NornicDB branch (label-resolved metadata read in
// relationships/nornicdb.go), issuing different Cypher than the Neo4j
// anchor read. The leg compares the exact Cypher sequence the seam issues
// against a direct CodeHandler.Mount on the same backend, and against the
// seam itself on Neo4j: dropped forwarding collapses the first pair's
// difference and breaks the second pair's equality.
func TestMountCodeRelationshipsForwardsGraphBackend(t *testing.T) {
	t.Parallel()

	serve := func(t *testing.T, backend GraphBackend, direct bool) []string {
		t.Helper()
		graph := &capturingRelationshipsGraph{}
		var mux *http.ServeMux
		if direct {
			mux = http.NewServeMux()
			(&CodeHandler{
				GraphBackend:         backend,
				Neo4j:                graph,
				Content:              &relGrantContentStore{entities: relGrantEntities()},
				Profile:              ProfileLocalAuthoritative,
				ContentRelationships: &relGrantContentBuilder{},
			}).Mount(mux)
		} else {
			mux = mountRelationshipsOnly(t, CodeRelationshipsDeps{
				GraphBackend:         backend,
				Neo4j:                graph,
				Content:              &relGrantContentStore{entities: relGrantEntities()},
				Profile:              ProfileLocalAuthoritative,
				ContentRelationships: &relGrantContentBuilder{},
			})
		}
		serveMountedRequest(t, mux, "/api/v0/code/relationships", relationshipsMountBody, querycontract.EnvelopeMIMEType)
		return graph.cyphers
	}

	seamNornic := serve(t, GraphBackendNornicDB, false)
	directNornic := serve(t, GraphBackendNornicDB, true)
	seamNeo4j := serve(t, GraphBackendNeo4j, false)

	if len(seamNornic) == 0 {
		t.Fatal("nornicdb seam leg issued no Cypher; the backend branch was not exercised")
	}
	if strings.Join(seamNornic, "\n") != strings.Join(directNornic, "\n") {
		t.Fatalf("nornicdb Cypher differs:\n direct %q\n seam   %q", directNornic, seamNornic)
	}
	if strings.Join(seamNornic, "\n") == strings.Join(seamNeo4j, "\n") {
		t.Fatalf("nornicdb seam Cypher equals the neo4j seam Cypher %q; GraphBackend is not reaching the handler", seamNeo4j)
	}
}
