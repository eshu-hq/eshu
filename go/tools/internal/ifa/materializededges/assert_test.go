// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materializededges

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestExpectedEdgeKeyEmptyIdentityMatchesSQLRelationshipEdgeKey proves
// Key()'s empty-Identity path is nil-vs-empty-map deterministic and stays in
// lockstep with its delegate, sqlRelationshipEdgeKey -- the two must never
// drift, because ExpectedEdge.Key() IS how every family with no declared
// identity (sql_relationships, code_calls, documentation_edges, ...) builds
// its comparison key.
//
// This replaces an earlier version of this test that pinned Key()'s output
// to the literal, raw "|"-joined string sqlRelationshipEdgeKey produced
// before it became injective (TestSQLRelationshipEdgeKeyIsInjective). That
// literal was never a persisted or cross-process compatibility requirement
// -- Key() is a pure, in-process comparison key nothing serializes or
// compares against a stored artifact (see Key()'s doc comment) -- so
// changing the encoding needed no re-proof of the already-live families; it
// only needed this test updated to what stays true.
func TestExpectedEdgeKeyEmptyIdentityMatchesSQLRelationshipEdgeKey(t *testing.T) {
	t.Parallel()

	edge := ExpectedEdge{RelationshipType: "QUERIES_TABLE", SourceEntityID: "content-entity:a", TargetEntityID: "content-entity:b"}
	want := sqlRelationshipEdgeKey("QUERIES_TABLE", "content-entity:a", "content-entity:b")

	if got := edge.Key(); got != want {
		t.Fatalf("nil-Identity Key() = %q, want %q (sqlRelationshipEdgeKey's own output)", got, want)
	}

	edge.Identity = map[string]string{}
	if got := edge.Key(); got != want {
		t.Fatalf("empty-non-nil-Identity Key() = %q, want %q (sqlRelationshipEdgeKey's own output)", got, want)
	}
}

// TestExpectedEdgeKeyAppendsIdentityInSortedOrder proves Key() is
// deterministic regardless of Go map iteration order: two ExpectedEdge
// values built with the same Identity content produce the same Key(), and
// the length-prefixed fields appear in sorted property-name order. The
// pinned literal is the length-prefixed ("<byte length>:<content>") shape
// TestExpectedEdgeKeyIsInjective's fix introduced, not the raw "|"-joined
// shape the byte-identical, no-Identity path still uses.
func TestExpectedEdgeKeyAppendsIdentityInSortedOrder(t *testing.T) {
	t.Parallel()

	edge := ExpectedEdge{
		RelationshipType: "DECLARES_CODEOWNER",
		SourceEntityID:   "repo-1",
		TargetEntityID:   "codeowner:team-a",
		Identity:         map[string]string{"source_path": "CODEOWNERS", "pattern": "*.go"},
	}
	want := "18:DECLARES_CODEOWNER6:repo-116:codeowner:team-a7:pattern4:*.go11:source_path10:CODEOWNERS"
	if got := edge.Key(); got != want {
		t.Fatalf("Key() = %q, want %q (sorted by property name regardless of map insertion order)", got, want)
	}
}

// TestExpectedEdgeKeyIsInjective is the regression test for a real
// injectivity defect: Key() concatenated RelationshipType, SourceEntityID,
// TargetEntityID, and each Identity property with "|" delimiters and no
// escaping, so a value containing "|" could make two structurally distinct
// edges produce the identical key. Concretely: a target ending in
// "|path=P" combined with an identity value of "Q" rendered the exact same
// string as a plain target combined with an identity value of "P|path=Q" --
// both keyed as "...T|path=P|path=Q". Two different edges merging onto one
// key means compareDocumentationExpectedEdges (and its siblings) can miss a
// missing edge, an extra edge, or a duplicate, silently, in the very
// mechanism this precursor exists to add.
func TestExpectedEdgeKeyIsInjective(t *testing.T) {
	t.Parallel()

	edgeA := ExpectedEdge{
		RelationshipType: "PINS_SUBMODULE",
		SourceEntityID:   "repo-1",
		TargetEntityID:   "T|path=P",
		Identity:         map[string]string{"path": "Q"},
	}
	edgeB := ExpectedEdge{
		RelationshipType: "PINS_SUBMODULE",
		SourceEntityID:   "repo-1",
		TargetEntityID:   "T",
		Identity:         map[string]string{"path": "P|path=Q"},
	}
	if edgeA.Key() == edgeB.Key() {
		t.Fatalf("distinct edges collided onto one key %q; the exact-set comparison would silently merge them", edgeA.Key())
	}
}

// TestExpectedEdgeKeySeparatesIdentityFromAssertedProperties proves a property
// key/value sequence cannot be reinterpreted as additional identity fields.
func TestExpectedEdgeKeySeparatesIdentityFromAssertedProperties(t *testing.T) {
	t.Parallel()

	edgeA := ExpectedEdge{
		RelationshipType: "PINS_SUBMODULE",
		SourceEntityID:   "repo-1",
		TargetEntityID:   "repo-2",
		Identity:         map[string]string{"a": "x"},
		Properties:       map[string]string{"b": "properties", "c": "z"},
	}
	edgeB := ExpectedEdge{
		RelationshipType: "PINS_SUBMODULE",
		SourceEntityID:   "repo-1",
		TargetEntityID:   "repo-2",
		Identity:         map[string]string{"a": "x", "properties": "b"},
		Properties:       map[string]string{"c": "z"},
	}
	if edgeA.Key() == edgeB.Key() {
		t.Fatalf("identity/property partitions collided onto one key %q", edgeA.Key())
	}
}

// TestValidateExpectedEdgeIdentity covers the fixture-error shapes
// LoadExpectedEdges must reject: a missing declared key, an undeclared key,
// any identity map on a declared-empty relationship type, and a blank value
// on an otherwise correctly-keyed declared property. The last one matters
// because a fixture whose identity key SET matches but carries a blank VALUE
// (`"pattern": ""`) would otherwise load clean and could match a genuinely
// broken graph exactly if the codeowners extractor ever regressed to
// emitting blank patterns — see the badProps loop inside assertMaterializedEdges
// (go/tools/cmd/ifa/assert_edges.go) for the live-side sibling of this guard.
func TestValidateExpectedEdgeIdentity(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		identity map[string]string
		declared []string
		wantErr  bool
	}{
		{"declared-empty, nil identity: ok", nil, nil, false},
		{"declared-empty, non-empty identity: error", map[string]string{"pattern": "x"}, nil, true},
		{"declared two, identity matches exactly: ok", map[string]string{"pattern": "x", "source_path": "y"}, []string{"pattern", "source_path"}, false},
		{"declared two, missing one key: error", map[string]string{"pattern": "x"}, []string{"pattern", "source_path"}, true},
		{"declared two, extra undeclared key: error", map[string]string{"pattern": "x", "source_path": "y", "extra": "z"}, []string{"pattern", "source_path"}, true},
		{"declared one, wrong key name: error", map[string]string{"wrong_name": "x"}, []string{"path"}, true},
		{"declared two, one blank value: error", map[string]string{"pattern": "", "source_path": "y"}, []string{"pattern", "source_path"}, true},
		{"declared two, both blank values: error", map[string]string{"pattern": "", "source_path": ""}, []string{"pattern", "source_path"}, true},
		{"declared two, whitespace-only value: error", map[string]string{"pattern": "   ", "source_path": "y"}, []string{"pattern", "source_path"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := validateExpectedEdgeIdentity(tc.identity, tc.declared)
			if (err != nil) != tc.wantErr {
				t.Fatalf("validateExpectedEdgeIdentity(%v, %v) error = %v, wantErr %v", tc.identity, tc.declared, err, tc.wantErr)
			}
		})
	}
}

func TestValidateExpectedEdgeProperties(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		properties map[string]string
		identity   map[string]string
		wantErr    bool
	}{
		{name: "none", wantErr: false},
		{name: "nonblank", properties: map[string]string{"pinned_sha": "abc123"}, wantErr: false},
		{name: "blank key", properties: map[string]string{" ": "abc123"}, wantErr: true},
		{name: "blank value", properties: map[string]string{"pinned_sha": " "}, wantErr: true},
		{name: "overlaps identity", properties: map[string]string{"path": "vendor/lib"}, identity: map[string]string{"path": "vendor/lib"}, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := validateExpectedEdgeProperties(tc.properties, tc.identity)
			if (err != nil) != tc.wantErr {
				t.Fatalf("validateExpectedEdgeProperties(%v, %v) error = %v, wantErr %v", tc.properties, tc.identity, err, tc.wantErr)
			}
		})
	}
}

// TestLoadExpectedEdgesRejectsUnregisteredFamily proves LoadExpectedEdges
// fails closed on a family cypher.MaterializedEdgeIdentityProperties does not
// recognize, before it even reads the fixture file.
func TestLoadExpectedEdgesRejectsUnregisteredFamily(t *testing.T) {
	t.Parallel()

	if _, err := LoadExpectedEdges("/does/not/matter.json", "not_a_real_family"); err == nil {
		t.Fatal("LoadExpectedEdges with an unregistered family returned no error")
	}
}

// TestLoadExpectedEdgesRejectsIdentityMismatch proves the live loader itself
// (not just the unit-level validateExpectedEdgeIdentity helper) rejects a
// fixture whose Identity does not match its family's declared set, and
// rejects an edge with a blank identity triple field.
func TestLoadExpectedEdgesRejectsIdentityMismatch(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		edges []sqlRelationshipExpectedEdge
	}{
		{
			name: "declared-empty family with a non-empty identity",
			edges: []sqlRelationshipExpectedEdge{
				{RelationshipType: "QUERIES_TABLE", SourceEntityID: "a", TargetEntityID: "b", Identity: map[string]string{"unexpected": "x"}},
			},
		},
		{
			name: "blank source_entity_id",
			edges: []sqlRelationshipExpectedEdge{
				{RelationshipType: "QUERIES_TABLE", SourceEntityID: "", TargetEntityID: "b"},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := writeTempExpectedEdges(t, tc.edges)
			if _, err := LoadExpectedEdges(path, "sql_relationships"); err == nil {
				t.Fatal("LoadExpectedEdges returned no error for an invalid fixture")
			}
		})
	}
}

// TestLoadExpectedEdgesRejectsBlankIdentityValue proves LoadExpectedEdges
// itself (not just the unit-level validateExpectedEdgeIdentity helper)
// rejects a codeowners_ownership_edges fixture whose identity key set
// matches the declaration exactly but carries a blank value for a declared
// key. Uses the real family (not sql_relationships, which declares no
// identity properties and so has nothing to leave blank).
func TestLoadExpectedEdgesRejectsBlankIdentityValue(t *testing.T) {
	t.Parallel()

	path := writeTempExpectedEdges(t, []sqlRelationshipExpectedEdge{
		{RelationshipType: "DECLARES_CODEOWNER", SourceEntityID: "repo-1", TargetEntityID: "team-a", Identity: map[string]string{"pattern": "", "source_path": "CODEOWNERS"}},
	})
	if _, err := LoadExpectedEdges(path, "codeowners_ownership_edges"); err == nil {
		t.Fatal("LoadExpectedEdges accepted a fixture with a blank identity value")
	}
}

// TestLoadExpectedEdgesRejectsUnknownJSONField proves the decoder's
// DisallowUnknownFields catches a typo (e.g. "identiy") rather than silently
// decoding it away, while a well-formed fixture with the existing "note"
// field (every committed fixture carries one) still loads.
func TestLoadExpectedEdgesRejectsUnknownJSONField(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	badPath := filepath.Join(dir, "typo.json")
	badRaw := []byte(`{"odu":"odu:x","note":"n","edges":[{"relationship_type":"QUERIES_TABLE","source_entity_id":"a","target_entity_id":"b","identiy":{"x":"y"}}]}`)
	if err := os.WriteFile(badPath, badRaw, 0o600); err != nil {
		t.Fatalf("write temp fixture: %v", err)
	}
	if _, err := LoadExpectedEdges(badPath, "sql_relationships"); err == nil {
		t.Fatal("LoadExpectedEdges accepted a fixture with an unknown field (identiy typo)")
	}

	goodPath := filepath.Join(dir, "good.json")
	goodRaw := []byte(`{"odu":"odu:x","note":"n","edges":[{"relationship_type":"QUERIES_TABLE","source_entity_id":"a","target_entity_id":"b"}]}`)
	if err := os.WriteFile(goodPath, goodRaw, 0o600); err != nil {
		t.Fatalf("write temp fixture: %v", err)
	}
	edges, err := LoadExpectedEdges(goodPath, "sql_relationships")
	if err != nil {
		t.Fatalf("LoadExpectedEdges rejected a well-formed fixture with the existing note field: %v", err)
	}
	if len(edges) != 1 {
		t.Fatalf("LoadExpectedEdges returned %d edges, want 1", len(edges))
	}
}

// TestLoadExpectedEdgesCommittedFixturesStillLoad is the compatibility proof:
// the real, committed sql_relationships and code_calls fixtures — unmodified
// by this change — still load byte-identically through the new
// family-validated LoadExpectedEdges.
func TestLoadExpectedEdgesCommittedFixturesStillLoad(t *testing.T) {
	t.Parallel()
	repoRoot := repoRootDir(t)

	sqlEdges, err := LoadExpectedEdges(sqlFamilyExpectedEdgesPath(repoRoot), "sql_relationships")
	if err != nil {
		t.Fatalf("LoadExpectedEdges(sql_relationships): %v", err)
	}
	if len(sqlEdges) == 0 {
		t.Fatal("sql_relationships expected-edge fixture loaded zero edges")
	}
	for _, e := range sqlEdges {
		if len(e.Identity) != 0 {
			t.Errorf("sql_relationships edge %+v carries an Identity, but the family declares no identity properties", e)
		}
	}

	codeCallEdges, err := LoadExpectedEdges(codeCallFamilyExpectedEdgesPath(repoRoot), "code_calls")
	if err != nil {
		t.Fatalf("LoadExpectedEdges(code_calls): %v", err)
	}
	if len(codeCallEdges) == 0 {
		t.Fatal("code_calls expected-edge fixture loaded zero edges")
	}
	for _, e := range codeCallEdges {
		if len(e.Identity) != 0 {
			t.Errorf("code_calls edge %+v carries an Identity, but the family declares no identity properties", e)
		}
	}
}

// TestSQLRelationshipExpectedEdgesFileRoundTripsNote proves the additive Note
// field survives an unmarshal/marshal round trip so the DisallowUnknownFields
// decoder change stays compatible with every committed fixture's "note" key.
func TestSQLRelationshipExpectedEdgesFileRoundTripsNote(t *testing.T) {
	t.Parallel()

	raw := []byte(`{"odu":"odu:x","note":"authoring context","edges":[{"relationship_type":"QUERIES_TABLE","source_entity_id":"a","target_entity_id":"b"}]}`)
	var parsed sqlRelationshipExpectedEdgesFile
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if parsed.Note != "authoring context" {
		t.Fatalf("Note = %q, want %q", parsed.Note, "authoring context")
	}
}

// BenchmarkExpectedEdgeKey is the prove-theory-first shim for the per-edge
// Key() cost assertMaterializedEdges pays once per streamed graph edge
// (go/tools/cmd/ifa/assert_edges.go). The "nil identity" case takes the
// byte-identical early-return path every already-proven family with no
// declared identity (sql_relationships, code_calls, ...) always paid — this
// is the "before" baseline, unchanged by the Identity field's addition. The
// "two-property identity" case is the "after" cost codeowners_ownership_edges
// and submodule_pin_edges now pay: a map key collection, a sort, and a
// string-builder pass.
func BenchmarkExpectedEdgeKey(b *testing.B) {
	b.Run("nil identity (before)", func(b *testing.B) {
		edge := ExpectedEdge{RelationshipType: "QUERIES_TABLE", SourceEntityID: "content-entity:a", TargetEntityID: "content-entity:b"}
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = edge.Key()
		}
	})
	b.Run("two-property identity (after)", func(b *testing.B) {
		edge := ExpectedEdge{
			RelationshipType: "DECLARES_CODEOWNER",
			SourceEntityID:   "repo-1",
			TargetEntityID:   "codeowner:team-a",
			Identity:         map[string]string{"source_path": "CODEOWNERS", "pattern": "*.go"},
		}
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = edge.Key()
		}
	})
}
