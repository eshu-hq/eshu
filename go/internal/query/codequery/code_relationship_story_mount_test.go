// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// storyMountBody resolves without touching Content: the entity_id short-circuits
// target resolution and the graph fake answers the bounded relationship rows,
// so a 200 proves the seam forwarded Neo4j.
const storyMountBody = `{"entity_id":"function-target","relationship_type":"CALLS","direction":"incoming","limit":1}`

// storyMountAmbiguousBody names a target the content double matches twice, so
// the route answers its 200 ambiguous story without ever reading the graph.
const storyMountAmbiguousBody = `{"target":"process_payment","repo_id":"repo-1","relationship_type":"CALLS","direction":"incoming","limit":1}`

// mountStoryOnly mounts the story seam under test and fails the test on mount
// error, so each test starts from a successfully mounted mux.
func mountStoryOnly(t *testing.T, deps CodeRelationshipsDeps) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := MountCodeRelationshipStory(mux, deps); err != nil {
		t.Fatalf("MountCodeRelationshipStory() error = %v", err)
	}
	return mux
}

// storyMountGraphRows answers every graph read with the two bounded CALLS
// rows the staying story test proves, so the seam's 200 carries relationship
// data only when Neo4j is forwarded.
func storyMountGraphRows() fakeGraphReader {
	return fakeGraphReader{
		run: func(context.Context, string, map[string]any) ([]map[string]any, error) {
			return []map[string]any{
				{
					"direction": "incoming", "type": "CALLS",
					"source_id": "function-caller", "source_name": "caller",
					"target_id": "function-target", "target_name": "process_payment",
				},
				{
					"direction": "incoming", "type": "CALLS",
					"source_id": "function-other", "source_name": "other",
					"target_id": "function-target", "target_name": "process_payment",
				},
			}, nil
		},
	}
}

// TestMountCodeRelationshipStoryRegistersOnlyStory proves the seam mounts
// exactly one route: the story serves 200 through the forwarded graph while
// the sibling relationships route stays unregistered (404) on the same mux.
func TestMountCodeRelationshipStoryRegistersOnlyStory(t *testing.T) {
	t.Parallel()

	mux := mountStoryOnly(t, CodeRelationshipsDeps{
		Neo4j:   storyMountGraphRows(),
		Profile: ProfileLocalAuthoritative,
	})

	rec := serveMountedRequest(t, mux, "/api/v0/code/relationships/story", storyMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("story status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "function-caller") {
		t.Errorf("body = %s, want the graph-forwarded caller row", rec.Body.String())
	}

	other := serveMountedRequest(t, mux, "/api/v0/code/relationships", storyMountBody, querycontract.EnvelopeMIMEType)
	if other.Code != http.StatusNotFound {
		t.Errorf("relationships status = %d, want 404 (seam must not register it); body = %s", other.Code, other.Body.String())
	}
}

// TestMountCodeRelationshipStoryEmptyProfileServes200Not501 proves the mount
// defaults an empty Profile to production: the story serves 200 with a
// production truth profile instead of failing the profile gate.
func TestMountCodeRelationshipStoryEmptyProfileServes200Not501(t *testing.T) {
	t.Parallel()

	mux := mountStoryOnly(t, CodeRelationshipsDeps{Neo4j: storyMountGraphRows()})

	rec := serveMountedRequest(t, mux, "/api/v0/code/relationships/story", storyMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty-profile status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	env := decodeCodeFlowEnvelope(t, rec)
	if env.Truth == nil || env.Truth.Profile != ProfileProduction {
		t.Fatalf("truth profile = %#v, want %q (empty deps profile must default to production)", env.Truth, ProfileProduction)
	}
}

// TestMountCodeRelationshipStoryNonEmptyProfilePassesThrough proves the mount
// leaves a non-empty Profile alone. The story capability is supported on every
// profile, so no profile can 501 here; instead the test pins the truth
// envelope echo: local_authoritative must survive the seam unchanged rather
// than being defaulted to production.
func TestMountCodeRelationshipStoryNonEmptyProfilePassesThrough(t *testing.T) {
	t.Parallel()

	mux := mountStoryOnly(t, CodeRelationshipsDeps{
		Neo4j:   storyMountGraphRows(),
		Profile: ProfileLocalAuthoritative,
	})

	rec := serveMountedRequest(t, mux, "/api/v0/code/relationships/story", storyMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("authoritative status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	env := decodeCodeFlowEnvelope(t, rec)
	if env.Truth == nil || env.Truth.Profile != ProfileLocalAuthoritative {
		t.Fatalf("truth profile = %#v, want %q (non-empty deps profile must pass through)", env.Truth, ProfileLocalAuthoritative)
	}
}

// storyParityCase is one byte-parity comparison between the seam mount and a
// direct CodeHandler.Mount serving the same story request.
type storyParityCase struct {
	name    string
	profile QueryProfile
	body    string
	accept  string
	content ContentStore
}

// TestMountCodeRelationshipStoryMatchesDirectMountByteParity proves the seam is
// a pure routing seam: for the resolved-story 200 (envelope and plain) and
// the ambiguous-target 200 the seam body is byte-identical to a direct
// CodeHandler.Mount serving the same request.
func TestMountCodeRelationshipStoryMatchesDirectMountByteParity(t *testing.T) {
	t.Parallel()

	ambiguousMatches := []EntityContent{
		{EntityID: "function-a", RepoID: "repo-1", RelativePath: "payments/charge.go", EntityType: "Function", EntityName: "process_payment", Language: "go", StartLine: 12, EndLine: 20},
		{EntityID: "function-b", RepoID: "repo-1", RelativePath: "billing/charge.go", EntityType: "Function", EntityName: "process_payment", Language: "go", StartLine: 44, EndLine: 59},
	}
	cases := []storyParityCase{
		{
			name:    "resolved/envelope",
			profile: ProfileLocalAuthoritative,
			body:    storyMountBody,
			accept:  querycontract.EnvelopeMIMEType,
		},
		{
			name:    "resolved/plain",
			profile: ProfileLocalAuthoritative,
			body:    storyMountBody,
		},
		{
			name:    "ambiguous/envelope",
			profile: ProfileLocalAuthoritative,
			body:    storyMountAmbiguousBody,
			accept:  querycontract.EnvelopeMIMEType,
			content: relationshipStoryContentStore{matches: ambiguousMatches},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			wantMux := http.NewServeMux()
			(&CodeHandler{Neo4j: storyMountGraphRows(), Content: tc.content, Profile: tc.profile}).Mount(wantMux)
			want := serveMountedRequest(t, wantMux, "/api/v0/code/relationships/story", tc.body, tc.accept)

			gotMux := mountStoryOnly(t, CodeRelationshipsDeps{
				Neo4j:   storyMountGraphRows(),
				Content: tc.content,
				Profile: tc.profile,
			})
			got := serveMountedRequest(t, gotMux, "/api/v0/code/relationships/story", tc.body, tc.accept)

			if want.Code != got.Code {
				t.Fatalf("status differs: direct = %d, seam = %d; seam body = %s", want.Code, got.Code, got.Body.String())
			}
			if want.Body.String() != got.Body.String() {
				t.Errorf("body differs:\n direct %s\n seam   %s", want.Body.String(), got.Body.String())
			}
			if got.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body = %s", got.Code, got.Body.String())
			}
			if tc.name == "resolved/envelope" && !strings.Contains(got.Body.String(), "function-caller") {
				t.Errorf("body = %s, want the graph-forwarded caller row", got.Body.String())
			}
			if tc.name == "ambiguous/envelope" && !strings.Contains(got.Body.String(), "ambiguous") {
				t.Errorf("body = %s, want the ambiguous target resolution", got.Body.String())
			}
		})
	}
}

// TestMountCodeRelationshipStoryForwardsReadersAndIgnoresBuilder pins what the
// parity legs cannot see. The content leg resolves the entity_id target
// through the forwarded Content store while the graph answers the rows, and
// the builder-call count stays zero even with a builder wired — the story
// never reads ContentRelationships. The nil-builder leg then proves the story
// needs no builder at all: it still serves 200 where the relationships route
// would staying-503.
func TestMountCodeRelationshipStoryForwardsReadersAndIgnoresBuilder(t *testing.T) {
	t.Parallel()

	t.Run("content-and-graph", func(t *testing.T) {
		t.Parallel()

		builder := &relGrantContentBuilder{}
		mux := mountStoryOnly(t, CodeRelationshipsDeps{
			Neo4j: storyMountGraphRows(),
			Content: relationshipStoryContentStore{
				entity: &EntityContent{
					EntityID: "function-target", EntityName: "process_payment",
					RepoID: "repo-1", RelativePath: "payments/charge.go",
					EntityType: "Function", Language: "go", StartLine: 12, EndLine: 20,
				},
			},
			Profile:              ProfileLocalAuthoritative,
			ContentRelationships: builder,
		})

		rec := serveMountedRequest(t, mux, "/api/v0/code/relationships/story", storyMountBody, querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusOK {
			t.Fatalf("content-leg status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "function-caller") {
			t.Errorf("body = %s, want the graph-forwarded caller row", rec.Body.String())
		}
		if builder.builtCount() != 0 {
			t.Errorf("builder calls = %d, want 0 (story must ignore ContentRelationships)", builder.builtCount())
		}
	})

	t.Run("nil-builder", func(t *testing.T) {
		t.Parallel()

		mux := mountStoryOnly(t, CodeRelationshipsDeps{
			Neo4j:   storyMountGraphRows(),
			Profile: ProfileLocalAuthoritative,
		})

		rec := serveMountedRequest(t, mux, "/api/v0/code/relationships/story", storyMountBody, querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusOK {
			t.Fatalf("nil-builder status = %d, want 200 (story needs no builder); body = %s", rec.Code, rec.Body.String())
		}
	})
}

// capturingStoryGraph records every Cypher string the story handler issues
// (Run and RunSingle in call order) and answers the bounded CALLS rows of
// the storyMountGraphRows fixture, so the backend-forwarding leg compares
// issued dialect text without a live graph.
type capturingStoryGraph struct {
	cyphers []string
}

func (g *capturingStoryGraph) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	g.cyphers = append(g.cyphers, cypher)
	rows, err := storyMountGraphRows().run(ctx, cypher, params)
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func (g *capturingStoryGraph) RunSingle(_ context.Context, cypher string, _ map[string]any) (map[string]any, error) {
	g.cyphers = append(g.cyphers, cypher)
	return nil, nil
}

// TestMountCodeRelationshipStoryForwardsGraphBackend pins GraphBackend
// forwarding, which status/body parity cannot see: every other story leg
// leaves GraphBackend unset (which resolves to Neo4j), so a seam that
// dropped the field would stay green. With GraphBackendNornicDB the story
// handler must take the NornicDB branch
// (relationshipStoryGraphRowsForDirection in story_reads.go), issuing
// different Cypher than the Neo4j anchor read. The leg compares the exact
// Cypher sequence the seam issues against a direct CodeHandler.Mount on the
// same backend, and against the seam itself on Neo4j: dropped forwarding
// collapses the first pair's difference and breaks the second pair's
// equality.
func TestMountCodeRelationshipStoryForwardsGraphBackend(t *testing.T) {
	t.Parallel()

	serve := func(t *testing.T, backend GraphBackend, direct bool) []string {
		t.Helper()
		graph := &capturingStoryGraph{}
		var mux *http.ServeMux
		if direct {
			mux = http.NewServeMux()
			(&CodeHandler{
				GraphBackend: backend,
				Neo4j:        graph,
				Profile:      ProfileLocalAuthoritative,
			}).Mount(mux)
		} else {
			mux = mountStoryOnly(t, CodeRelationshipsDeps{
				GraphBackend: backend,
				Neo4j:        graph,
				Profile:      ProfileLocalAuthoritative,
			})
		}
		serveMountedRequest(t, mux, "/api/v0/code/relationships/story", storyMountBody, querycontract.EnvelopeMIMEType)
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

// storyFallbackBody exercises the no-graph content fallback: with Neo4j nil
// relationshipStoryRelationshipsForType reaches the builder via
// relationshipsFromEntity, and direction outgoing with type REFERENCES
// selects the grant builder's emitted neighbour row.
const storyFallbackBody = `{"entity_id":"function-target","relationship_type":"REFERENCES","direction":"outgoing","limit":1}`

// storyFallbackEntity resolves the storyFallbackBody entity_id through
// Content.GetEntityContent on the no-graph path, mirroring the entity the
// graph-path legs use.
func storyFallbackEntity() *EntityContent {
	return &EntityContent{
		EntityID: "function-target", EntityName: "process_payment",
		RepoID: "repo-1", RelativePath: "payments/charge.go",
		EntityType: "Function", Language: "go", StartLine: 12, EndLine: 20,
	}
}

// TestMountCodeRelationshipStoryForwardsContentRelationshipsOnNoGraphFallback
// pins the ContentRelationships forwarding the graph-path legs cannot see:
// every other story leg wires a non-nil graph, so
// relationshipStoryRelationshipsForType never reaches the
// relationshipsFromEntity branch and a seam dropping ContentRelationships
// stays green. The fallback leg mounts with Neo4j nil so the content
// fallback answers the 200 through the forwarded builder (byte-identical to
// a direct CodeHandler.Mount), and the nil-builder leg proves the failure is
// identical too: without a builder the fallback read fails (500 today via
// writeCodeReadFailure, not the relationships route's staying 503).
func TestMountCodeRelationshipStoryForwardsContentRelationshipsOnNoGraphFallback(t *testing.T) {
	t.Parallel()

	serve := func(t *testing.T, direct bool, wantNil bool) (*httptest.ResponseRecorder, *relGrantContentBuilder) {
		t.Helper()
		builder := wantBuilder(wantNil)
		counting, ok := builder.(*relGrantContentBuilder)
		if !ok {
			counting = &relGrantContentBuilder{}
		}
		content := relationshipStoryContentStore{entity: storyFallbackEntity()}
		if direct {
			mux := http.NewServeMux()
			(&CodeHandler{
				Neo4j:                nil,
				Content:              content,
				Profile:              ProfileLocalAuthoritative,
				ContentRelationships: builder,
			}).Mount(mux)
			return serveMountedRequest(t, mux, "/api/v0/code/relationships/story", storyFallbackBody, querycontract.EnvelopeMIMEType), counting
		}
		mux := mountStoryOnly(t, CodeRelationshipsDeps{
			Neo4j:                nil,
			Content:              content,
			Profile:              ProfileLocalAuthoritative,
			ContentRelationships: builder,
		})
		return serveMountedRequest(t, mux, "/api/v0/code/relationships/story", storyFallbackBody, querycontract.EnvelopeMIMEType), counting
	}

	t.Run("content-fallback", func(t *testing.T) {
		t.Parallel()

		want, _ := serve(t, true, false)
		got, seamBuilder := serve(t, false, false)

		if want.Code != got.Code {
			t.Fatalf("status differs: direct = %d, seam = %d; seam body = %s", want.Code, got.Code, got.Body.String())
		}
		if want.Body.String() != got.Body.String() {
			t.Errorf("body differs:\n direct %s\n seam   %s", want.Body.String(), got.Body.String())
		}
		if got.Code != http.StatusOK {
			t.Fatalf("fallback status = %d, want 200; body = %s", got.Code, got.Body.String())
		}
		if !strings.Contains(got.Body.String(), "process_paymentNeighbour") {
			t.Errorf("body = %s, want the builder-emitted neighbour marker", got.Body.String())
		}
		if !strings.Contains(got.Body.String(), "postgres_content_store") {
			t.Errorf("body = %s, want the content-fallback source_backend", got.Body.String())
		}
		if seamBuilder.builtCount() != 1 {
			t.Errorf("builder calls = %d, want 1 (fallback 200 must come through the forwarded builder)", seamBuilder.builtCount())
		}
	})

	t.Run("nil-builder", func(t *testing.T) {
		t.Parallel()

		want, _ := serve(t, true, true)
		got, _ := serve(t, false, true)

		if want.Code != got.Code {
			t.Fatalf("status differs: direct = %d, seam = %d; seam body = %s", want.Code, got.Code, got.Body.String())
		}
		if want.Body.String() != got.Body.String() {
			t.Errorf("body differs:\n direct %s\n seam   %s", want.Body.String(), got.Body.String())
		}
		if got.Code != http.StatusInternalServerError {
			t.Fatalf("nil-builder status = %d, want 500 (the story fallback read fails without a builder); body = %s", got.Code, got.Body.String())
		}
	})
}
