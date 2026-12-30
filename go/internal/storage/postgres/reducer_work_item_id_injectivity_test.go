// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	supplyevidence "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"
)

// legacyReducerWorkItemID reproduces the pre-#11215 derivation for tests that
// seed a row under the id an older binary wrote. Production code must never
// call it: it rewrites ':' and '/' to '_' and joins with '_' without
// escaping, so distinct tuples collide on one work_item_id.
func legacyReducerWorkItemID(intent runtime.ReducerIntent) string {
	parts := []string{intent.ScopeID, intent.GenerationID, string(intent.Domain), intent.EntityKey}
	sanitized := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		part = strings.ReplaceAll(part, ":", "_")
		part = strings.ReplaceAll(part, "/", "_")
		sanitized = append(sanitized, part)
	}
	return "reducer_" + strings.Join(sanitized, "_")
}

// TestReducerWorkItemIDIsInjective is the #11215 regression: 12 of the
// 13 pairs below shared one work_item_id under the legacy sanitized join,
// so the second intent was coalesced away by ON CONFLICT DO NOTHING; the
// domain-suffix pair is a distinctness guard that never collided. The
// derived id now appends a length-framed hash of the raw tuple, so
// distinct (scope, generation, domain, entity key) tuples get distinct
// ids while the readable sanitized form stays as the prefix. The three
// framing pairs after the table additionally pin the 8-byte length
// framing itself: each shares the readable prefix yet its unframed
// concatenation collides, so dropping the framing (hash.Write(part)
// only) merges them.
func TestReducerWorkItemIDIsInjective(t *testing.T) {
	t.Parallel()

	intent := func(scope, generation, entityKey string) runtime.ReducerIntent {
		return runtime.ReducerIntent{
			ScopeID:      scope,
			GenerationID: generation,
			Domain:       reducer.DomainWorkloadMaterialization,
			EntityKey:    entityKey,
		}
	}
	advisory := func(entityKey string) runtime.ReducerIntent {
		return runtime.ReducerIntent{
			ScopeID:      supplyevidence.AdvisoryGroupsSyntheticScope,
			GenerationID: supplyevidence.AdvisoryGroupsSyntheticGenesis,
			Domain:       reducercontract.DomainAdvisoryGroupProjection,
			EntityKey:    entityKey,
		}
	}
	cases := []struct {
		name string
		a, b runtime.ReducerIntent
	}{
		{"colon versus slash in the entity key", intent("s", "g", "repo:a/b"), intent("s", "g", "repo:a:b")},
		{"slash versus underscore in the entity key", intent("s", "g", "grp/sub_proj"), intent("s", "g", "grp_sub/proj")},
		{"a:b versus a/b versus a_b: colon pair", intent("s", "g", "a:b"), intent("s", "g", "a/b")},
		{"a:b versus a/b versus a_b: slash pair", intent("s", "g", "a/b"), intent("s", "g", "a_b")},
		{"a:b versus a/b versus a_b: underscore pair", intent("s", "g", "a:b"), intent("s", "g", "a_b")},
		{"underscore moves across the scope and generation boundary", intent("s_1", "g", "e"), intent("s", "1_g", "e")},
		{"advisory synthetic slot, group colon versus slash", advisory("advisory_group:GHSA:a/b"), advisory("advisory_group:GHSA:a:b")},
		{"advisory synthetic slot, group slash versus underscore", advisory("advisory_group:grp/sub_proj"), advisory("advisory_group:grp_sub/proj")},
		{"payload-style entity keys", intent("git-repository-scope:grp/sub_proj", "gen-1", "workload_materialization:git-repository-scope:grp/sub_proj"), intent("git-repository-scope:grp_sub/proj", "gen-1", "workload_materialization:git-repository-scope:grp_sub/proj")},
		{"empty entity key boundary shift", runtime.ReducerIntent{ScopeID: "s_g", GenerationID: "d", Domain: reducercontract.Domain("x")}, runtime.ReducerIntent{ScopeID: "s", GenerationID: "g", Domain: reducercontract.Domain("d"), EntityKey: "x"}},
		{"empty entity key versus domain-suffix entity key", intent("s", "g", ""), intent("s", "g_"+string(reducer.DomainWorkloadMaterialization), "")},
		{"surrounding spaces are raw tuple bytes", intent(" s", "g", "e"), intent("s", "g", "e")},
		{"trailing space in entity key is a raw tuple byte", intent("s", "g", "e "), intent("s", "g", "e")},
	}
	legacyCollisions := 0
	for _, tc := range cases {
		if legacyReducerWorkItemID(tc.a) == legacyReducerWorkItemID(tc.b) {
			legacyCollisions++
		}
	}
	if legacyCollisions != 12 {
		t.Fatalf("legacy-colliding pairs = %d of %d, want 12 (the domain-suffix pair never collided); update the count above",
			legacyCollisions, len(cases))
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.a.ScopeID == tc.b.ScopeID && tc.a.GenerationID == tc.b.GenerationID &&
				tc.a.Domain == tc.b.Domain && tc.a.EntityKey == tc.b.EntityKey {
				t.Fatalf("test bug: the two intents are identical")
			}
			idA, idB := reducerqueue.ReducerWorkItemID(tc.a), reducerqueue.ReducerWorkItemID(tc.b)
			if idA == idB {
				t.Fatalf("reducerqueue.ReducerWorkItemID collides: both %q for %+v vs %+v", idA, tc.a, tc.b)
			}
		})
	}

	// Length-framing pins: each pair shares the legacy readable prefix
	// (so it exercises the framing, not the sanitizer) while the raw
	// parts concatenate identically without framing — ("a "+"b") vs
	// ("a"+" b") — so only the 8-byte big-endian length prefix keeps the
	// derived ids distinct. Removing the framing must turn these red.
	domIntent := func(scope, generation string, domain reducercontract.Domain, entityKey string) runtime.ReducerIntent {
		return runtime.ReducerIntent{
			ScopeID:      scope,
			GenerationID: generation,
			Domain:       domain,
			EntityKey:    entityKey,
		}
	}
	framing := []struct {
		name string
		a, b runtime.ReducerIntent
	}{
		{"space shifts across the scope and generation boundary", intent("a ", "b", "e"), intent("a", " b", "e")},
		{"space shifts across the domain and entity key boundary", domIntent("s", "g", "d ", "e"), domIntent("s", "g", "d", " e")},
		{"empty versus space with compensating shift keeps the readable prefix", intent("a ", "", "e"), intent("a", " ", "e")},
	}
	for _, tc := range framing {
		if legacyReducerWorkItemID(tc.a) != legacyReducerWorkItemID(tc.b) {
			t.Fatalf("test bug: framing pair %q shares no readable prefix: %q vs %q",
				tc.name, legacyReducerWorkItemID(tc.a), legacyReducerWorkItemID(tc.b))
		}
	}
	for _, tc := range framing {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			idA, idB := reducerqueue.ReducerWorkItemID(tc.a), reducerqueue.ReducerWorkItemID(tc.b)
			if idA == idB {
				t.Fatalf("reducerqueue.ReducerWorkItemID collides on length-framing pin: both %q for %+v vs %+v", idA, tc.a, tc.b)
			}
		})
	}
}

// TestReducerWorkItemIDKeepsReadablePrefixWithHashSuffix pins the #11215
// arbiter-C shape: the legacy sanitized readable form, then "_", then the
// first 16 lowercase hex chars of SHA-256. Operators keep grep-able ids;
// identity rides the suffix.
func TestReducerWorkItemIDKeepsReadablePrefixWithHashSuffix(t *testing.T) {
	t.Parallel()

	intent := runtime.ReducerIntent{
		ScopeID:      "git-repository-scope:grp/sub_proj",
		GenerationID: "gen-1",
		Domain:       reducer.DomainWorkloadMaterialization,
		EntityKey:    "workload_materialization:git-repository-scope:grp/sub_proj",
	}
	id := reducerqueue.ReducerWorkItemID(intent)
	prefix := legacyReducerWorkItemID(intent) + "_"
	if !strings.HasPrefix(id, prefix) {
		t.Fatalf("id = %q, want readable prefix %q", id, prefix)
	}
	suffix := strings.TrimPrefix(id, prefix)
	if len(suffix) != 16 {
		t.Fatalf("hash suffix = %q (len %d), want 16 hex chars", suffix, len(suffix))
	}
	for _, r := range suffix {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			t.Fatalf("hash suffix %q contains non-lowercase-hex %q", suffix, r)
		}
	}
	if strings.ContainsAny(id, ":/") {
		t.Fatalf("id contains unsanitized chars: %q", id)
	}
	// Determinism: the same raw tuple always derives the same id.
	if again := reducerqueue.ReducerWorkItemID(intent); again != id {
		t.Fatalf("id not deterministic: %q vs %q", id, again)
	}
}

// BenchmarkReducerWorkItemID prices the #11215 suffix: one SHA-256 over a
// length-framed tuple per derivation, on the enqueue hot path.
func BenchmarkReducerWorkItemID(b *testing.B) {
	intent := runtime.ReducerIntent{
		ScopeID:      "git-repository-scope:grp/sub_proj",
		GenerationID: "gen-1",
		Domain:       reducer.DomainWorkloadMaterialization,
		EntityKey:    "workload_materialization:git-repository-scope:grp/sub_proj",
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = reducerqueue.ReducerWorkItemID(intent)
	}
}
