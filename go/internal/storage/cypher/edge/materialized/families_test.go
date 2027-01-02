// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materialized

import (
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

// TestSingleTypeFamiliesDeclareExactlyOneType keeps the table honest about what
// it is for.
//
// Multi-type families (code_calls, inheritance_edges) deliberately live next to
// their writers because their reasoning spans several templates. If a family
// here ever grows a second type, that reasoning has to move rather than being
// quietly appended to a table whose whole premise is one type per family.
func TestSingleTypeFamiliesDeclareExactlyOneType(t *testing.T) {
	t.Parallel()

	for family, entry := range singleTypeMaterializedEdgeFamilies {
		if len(entry.EdgeTypes) != 1 {
			t.Errorf("family %q declares %d edge types; move it beside its writer with its own registry and reasoning, like code_calls and inheritance_edges",
				family, len(entry.EdgeTypes))
		}
	}
}

// TestSingleTypeMaterializedEdgeTypesFailsClosed proves an unregistered family
// reports absence rather than an empty set.
//
// A caller that mistook "no entry" for "no edge types" would make the live gate
// assert nothing and pass any graph vacuously — the exact false-green the #5543
// waiver rows exist to prevent.
func TestSingleTypeMaterializedEdgeTypesFailsClosed(t *testing.T) {
	t.Parallel()

	if got, ok := SingleTypeMaterializedEdgeTypes("no_such_family"); ok {
		t.Errorf("unregistered family reported ok=true with %v; it must fail closed", got)
	}
	if _, ok := SingleTypeMaterializedEdgeTypes("runs_in"); !ok {
		t.Error("registered family runs_in reported ok=false")
	}
}

// TestSingleTypeMaterializedEdgeTypesReturnsACopy stops a caller shrinking what
// the live gate asserts for the rest of the process.
func TestSingleTypeMaterializedEdgeTypesReturnsACopy(t *testing.T) {
	t.Parallel()

	first, ok := SingleTypeMaterializedEdgeTypes("runs_in")
	if !ok {
		t.Fatal("runs_in is not registered")
	}
	delete(first, "RUNS_IN")

	second, _ := SingleTypeMaterializedEdgeTypes("runs_in")
	if _, ok := second["RUNS_IN"]; !ok {
		t.Error("deleting from a returned map mutated the package registry; the accessor must return a copy")
	}
}

// identityMergePropertyOpen finds a relationship-MERGE property map in
// MERGE-pattern edge-bracket position (`-[var:TYPE {`, or the anonymous
// `-[:TYPE {` Cypher also allows) carrying an inline property map — the
// shape a family's write template uses when it folds a property into its
// relationship MERGE key. It requires the `-[` edge-bracket prefix so a node
// pattern with properties (`(repo:Repository {id: ...})`) is never mistaken
// for a relationship MERGE. The relationship variable before the colon is
// OPTIONAL: every production MERGE in this package happens to bind one
// today, but Cypher does not require it, and a pattern that did would
// silently miss a property-keyed anonymous MERGE.
var identityMergePropertyOpen = regexp.MustCompile(`-\[\s*(?:[A-Za-z_][A-Za-z0-9_]*)?\s*:\s*[A-Z][A-Z0-9_]*\s*\{`)

// identityMatchingBrace returns the index in cypher of the '}' that closes
// the '{' at index open, counting nested '(){}[]' so a property value
// containing a function call or literal balances correctly, or -1 if it
// never closes. Mirrors matchingParenIndex in
// unwind_bare_match_set_gate_test.go for the same reason: a naive
// non-greedy match on the first '}' would stop inside a nested literal.
func identityMatchingBrace(cypher string, open int) int {
	depth := 0
	for i := open; i < len(cypher); i++ {
		switch cypher[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
			if cypher[i] == '}' && depth == 0 {
				return i
			}
		}
	}
	return -1
}

// identityTopLevelSegments splits value on commas at bracket depth zero, so a
// comma inside a nested call or literal (e.g. `coalesce(row.a, row.b)`) does
// not split a single property assignment into two.
func identityTopLevelSegments(value string) []string {
	var segments []string
	depth := 0
	start := 0
	for i, r := range value {
		switch r {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case ',':
			if depth == 0 {
				segments = append(segments, value[start:i])
				start = i + 1
			}
		}
	}
	segments = append(segments, value[start:])
	return segments
}

// identityPropertyKey extracts the property name from one `key: value`
// segment of a Cypher property map.
func identityPropertyKey(segment string) (string, bool) {
	idx := strings.IndexByte(segment, ':')
	if idx < 0 {
		return "", false
	}
	key := strings.TrimSpace(segment[:idx])
	if key == "" {
		return "", false
	}
	return key, true
}

// identityPropertiesFromCypher extracts the sorted property names of the
// (assumed single) relationship-MERGE property map in cypher — a family's own
// held IdentityCypher write template — or nil if its MERGE keys on endpoints
// alone. This inspects only the one known write-path const each family
// declares in families.go, never package doc comments or
// unrelated source, so — unlike the source-directory scan this replaces — it
// has no comment-exclusion failure mode.
func identityPropertiesFromCypher(cypher string) []string {
	loc := identityMergePropertyOpen.FindStringIndex(cypher)
	if loc == nil {
		return nil
	}
	openBrace := loc[1] - 1
	closeBrace := identityMatchingBrace(cypher, openBrace)
	if closeBrace < 0 {
		return nil
	}
	var props []string
	for _, seg := range identityTopLevelSegments(cypher[openBrace+1 : closeBrace]) {
		if key, ok := identityPropertyKey(seg); ok {
			props = append(props, key)
		}
	}
	sort.Strings(props)
	return props
}

// TestIdentityPropertiesFromCypher is the unit-level proof for the scanner
// itself: the flat property-bearing shape (DECLARES_CODEOWNER), a
// property-less relationship MERGE (must extract nothing), a node property
// map (must not be mistaken for a relationship MERGE), and a nested-call
// property value.
func TestIdentityPropertiesFromCypher(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		cypher string
		want   []string
	}{
		{
			name:   "flat two-property identity",
			cypher: `MERGE (repo)-[rel:DECLARES_CODEOWNER {pattern: row.pattern, source_path: row.source_path}]->(team)`,
			want:   []string{"pattern", "source_path"},
		},
		{
			name:   "property-less relationship MERGE extracts nothing",
			cypher: `MERGE (source)-[rel:CALLS]->(target)`,
			want:   nil,
		},
		{
			name:   "node property map is not mistaken for a relationship MERGE",
			cypher: `MERGE (repo:Repository {id: row.repo_id})`,
			want:   nil,
		},
		{
			name:   "nested-call property value does not split the segment early",
			cypher: `MERGE (a)-[rel:EXAMPLE {key: coalesce(row.a, row.b)}]->(b)`,
			want:   []string{"key"},
		},
		{
			name:   "anonymous relationship (no bound variable) is not missed",
			cypher: `MERGE (repo)-[:DECLARES_CODEOWNER {pattern: row.pattern, source_path: row.source_path}]->(team)`,
			want:   []string{"pattern", "source_path"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := identityPropertiesFromCypher(tc.cypher)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("identityPropertiesFromCypher(%q) = %#v, want %#v", tc.cypher, got, tc.want)
			}
		})
	}
}

// TestSingleTypeFamilyIdentityMatchesWriteCypher is the drift guard: for
// every singleTypeMaterializedEdgeFamilies entry, it extracts the
// relationship-MERGE property map straight out of the family's own held
// IdentityCypher write template and asserts it matches the declared
// IdentityProperties exactly — in both directions, since a set-equality
// mismatch fires whether the write Cypher gained a property the declaration
// omits or the declaration names one the write Cypher no longer has. This is
// the const-reference sibling of TestMaterializedEdgeFamilyRegistryMatchesItsRetract
// above: it holds the real write const (not a copy of its text or a scan of
// the whole package's sources), so it cannot mistake a doc comment that
// quotes example Cypher for a production template.
func TestSingleTypeFamilyIdentityMatchesWriteCypher(t *testing.T) {
	t.Parallel()

	for family, entry := range singleTypeMaterializedEdgeFamilies {
		t.Run(family, func(t *testing.T) {
			t.Parallel()
			got := identityPropertiesFromCypher(entry.IdentityCypher)
			want := append([]string(nil), entry.IdentityProperties...)
			sort.Strings(want)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("family %q: write Cypher MERGE identity properties = %v, want %v (materializedEdgeFamily.IdentityProperties declaration)", family, got, want)
			}
		})
	}
}

// TestMaterializedEdgeIdentityByFamilyIsTotal locks the union of
// singleTypeMaterializedEdgeFamilies and materializedEdgeIdentityByFamily to
// the reducer's materialized-edge enumerations, in both directions: a family
// with no identity declaration would let
// TestSingleTypeFamilyIdentityMatchesWriteCypher silently skip it, and a
// stale declaration for a family neither enumeration names would mislead a
// reader into thinking it is still gated.
//
// The two directions are deliberately asymmetric, because the two halves of
// the reducer's materialized-edge surface are at different stages (#6181,
// #6228):
//
//   - REQUIRED for every reducer.MaterializedEdgeFamilies() (shared-projection)
//     family. That half is fully covered, so a shared family with no identity
//     declaration is a registration bug.
//   - PERMITTED for a reducer.DirectMaterializedEdgeFamilies() family. Most of
//     the direct half is still honestly waived and unregistered, so requiring
//     a declaration from all of them would land a red for every family whose
//     waiver already states the same gap. A direct family registers here on
//     the change that gives it a vacuity guard, not before.
//
// A declaration for a family NEITHER enumeration names is stale in both
// halves and still fails.
func TestMaterializedEdgeIdentityByFamilyIsTotal(t *testing.T) {
	t.Parallel()

	shared := reducer.MaterializedEdgeFamilies()
	if len(shared) == 0 {
		t.Fatal("reducer.MaterializedEdgeFamilies() returned zero families; the required direction below would assert nothing")
	}
	required := make(map[string]struct{}, len(shared))
	for _, family := range shared {
		required[family] = struct{}{}
	}

	direct := reducer.DirectMaterializedEdgeFamilies()
	if len(direct) == 0 {
		t.Fatal("reducer.DirectMaterializedEdgeFamilies() returned zero families; every registered direct family would report as stale")
	}
	permitted := make(map[string]struct{}, len(shared)+len(direct))
	for _, family := range shared {
		permitted[family] = struct{}{}
	}
	for _, family := range direct {
		permitted[family] = struct{}{}
	}

	have := make(map[string]struct{}, len(singleTypeMaterializedEdgeFamilies)+len(materializedEdgeIdentityByFamily))
	for family := range singleTypeMaterializedEdgeFamilies {
		have[family] = struct{}{}
	}
	for family := range materializedEdgeIdentityByFamily {
		have[family] = struct{}{}
	}

	var missing, stale []string
	for family := range required {
		if _, ok := have[family]; !ok {
			missing = append(missing, family)
		}
	}
	for family := range have {
		if _, ok := permitted[family]; !ok {
			stale = append(stale, family)
		}
	}
	sort.Strings(missing)
	sort.Strings(stale)

	if len(missing) > 0 {
		t.Errorf("reducer.MaterializedEdgeFamilies() names %v with no identity declaration; register it in singleTypeMaterializedEdgeFamilies or materializedEdgeIdentityByFamily (empty if the family MERGEs on endpoints alone) before it can be gated", missing)
	}
	if len(stale) > 0 {
		t.Errorf("identity declared for %v, which neither reducer.MaterializedEdgeFamilies() nor reducer.DirectMaterializedEdgeFamilies() enumerates; remove the stale entry", stale)
	}
}

// TestRegisteredDirectFamiliesAreEnumeratedAsDirect stops the permitted
// direction of the test above from turning into a hole.
//
// Relaxing `stale` to shared ∪ direct is what lets a direct family register
// here ahead of its coverage row. This check keeps that concession narrow: a
// family in this table that is neither shared nor direct is already caught
// above, and one that IS direct must be direct in the reducer's own
// enumeration rather than because a maintainer said so here. Without it, the
// only thing separating a legitimate early registration from a typo'd family
// name would be that both happen to be absent from the shared list.
func TestRegisteredDirectFamiliesAreEnumeratedAsDirect(t *testing.T) {
	t.Parallel()

	shared := make(map[string]struct{})
	for _, family := range reducer.MaterializedEdgeFamilies() {
		shared[family] = struct{}{}
	}
	direct := make(map[string]struct{})
	for _, family := range reducer.DirectMaterializedEdgeFamilies() {
		direct[family] = struct{}{}
	}
	if len(direct) == 0 {
		t.Fatal("reducer.DirectMaterializedEdgeFamilies() returned zero families; this check would pass vacuously")
	}

	var registeredDirect []string
	for family := range singleTypeMaterializedEdgeFamilies {
		if _, isShared := shared[family]; isShared {
			continue
		}
		if _, isDirect := direct[family]; !isDirect {
			t.Errorf("family %q is registered in singleTypeMaterializedEdgeFamilies but is neither a shared-projection nor a direct-materialization family", family)
			continue
		}
		registeredDirect = append(registeredDirect, family)
	}
	sort.Strings(registeredDirect)
	t.Logf("direct-materialization families registered ahead of a coverage row: %v", registeredDirect)
}

// TestMaterializedEdgeIdentityPropertiesFailsClosed proves an unregistered
// family returns an error rather than an empty, silently-passing set.
func TestMaterializedEdgeIdentityPropertiesFailsClosed(t *testing.T) {
	t.Parallel()

	if _, err := MaterializedEdgeIdentityProperties("no_such_family"); err == nil {
		t.Fatal("MaterializedEdgeIdentityProperties(no_such_family) returned no error, want a fail-closed error")
	}
	if _, err := MaterializedEdgeIdentityProperties("codeowners_ownership_edges"); err != nil {
		t.Fatalf("MaterializedEdgeIdentityProperties(codeowners_ownership_edges) returned an error for a registered family: %v", err)
	}
}

// TestMaterializedEdgeIdentityPropertiesReturnsACopy stops a caller mutating
// the package-level tables through the returned map or its property slices.
func TestMaterializedEdgeIdentityPropertiesReturnsACopy(t *testing.T) {
	t.Parallel()

	first, err := MaterializedEdgeIdentityProperties("codeowners_ownership_edges")
	if err != nil {
		t.Fatalf("MaterializedEdgeIdentityProperties: %v", err)
	}
	first["DECLARES_CODEOWNER"][0] = "mutated"
	first["EXTRA_TYPE"] = []string{"should not persist"}

	second, err := MaterializedEdgeIdentityProperties("codeowners_ownership_edges")
	if err != nil {
		t.Fatalf("MaterializedEdgeIdentityProperties: %v", err)
	}
	want := map[string][]string{"DECLARES_CODEOWNER": {"pattern", "source_path"}}
	if !reflect.DeepEqual(second, want) {
		t.Fatalf("MaterializedEdgeIdentityProperties second call = %v, want %v (mutation through the first call's return leaked into the table)", second, want)
	}
}

// TestMaterializedEdgeIdentityPropertiesMatchTheirMergeKeys pins the
// property-keyed families' declared identity against the literal property names
// their MERGE templates use, so a reviewer can see the exact expected values
// without cross-referencing the writer files.
func TestMaterializedEdgeIdentityPropertiesMatchTheirMergeKeys(t *testing.T) {
	t.Parallel()

	cases := []struct {
		family string
		want   map[string][]string
	}{
		{"codeowners_ownership_edges", map[string][]string{"DECLARES_CODEOWNER": {"pattern", "source_path"}}},
		{"submodule_pin_edges", map[string][]string{"PINS_SUBMODULE": {"path"}}},
		{"workload_dependency", map[string][]string{"DEPENDS_ON": {"identity_key"}}},
		{"repo_dependency", map[string][]string{"RUNS_ON": {"identity_key"}}},
	}
	for _, tc := range cases {
		t.Run(tc.family, func(t *testing.T) {
			t.Parallel()
			got, err := MaterializedEdgeIdentityProperties(tc.family)
			if err != nil {
				t.Fatalf("MaterializedEdgeIdentityProperties(%s): %v", tc.family, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("MaterializedEdgeIdentityProperties(%s) = %v, want %v", tc.family, got, tc.want)
			}
		})
	}
}

func TestSingleTypeMaterializedEdgeTypesIncludesTerraformStateCloud(t *testing.T) {
	t.Parallel()

	got, ok := SingleTypeMaterializedEdgeTypes("tfstate_cloud")
	if !ok {
		t.Fatal("SingleTypeMaterializedEdgeTypes(tfstate_cloud) reported ok=false")
	}
	want := map[string]string{
		"APPLIED_AS": "terraform-state-to-cloud-resource exact ARN edge (AppliedAsEdgeWriter in storage/cypher/cloud/tfstate)",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SingleTypeMaterializedEdgeTypes(tfstate_cloud) = %v, want %v", got, want)
	}
}

func TestSingleTypeMaterializedEdgeFamiliesCodeMetadataUseGenericTemplates(t *testing.T) {
	t.Parallel()

	rd := singleTypeMaterializedEdgeFamilies["runtime_declaration"]
	if !strings.Contains(rd.IdentityCypher, "MERGE (source)-[rel:DECLARES_RUNTIME]->(target)") {
		t.Fatalf("runtime_declaration IdentityCypher missing generic MERGE:\n%s", rd.IdentityCypher)
	}
	if !strings.Contains(rd.RetractCypher, "coalesce(rel.rule_pack, $rule_pack) = $rule_pack") {
		t.Fatalf("runtime_declaration RetractCypher missing rule_pack fence:\n%s", rd.RetractCypher)
	}

	co := singleTypeMaterializedEdgeFamilies["codeowners_ownership_edges"]
	if !strings.Contains(co.IdentityCypher, "MERGE (source)-[rel:DECLARES_CODEOWNER {pattern: row.pattern, source_path: row.source_path}]->(target)") {
		t.Fatalf("codeowners_ownership_edges IdentityCypher missing generic property-keyed MERGE:\n%s", co.IdentityCypher)
	}
	if !strings.Contains(co.RetractCypher, "coalesce(rel.rule_pack, $rule_pack) = $rule_pack") {
		t.Fatalf("codeowners_ownership_edges RetractCypher missing rule_pack fence:\n%s", co.RetractCypher)
	}
}

func TestSingleTypeMaterializedEdgeTypesIncludesLateralAndRulePackPilots(t *testing.T) {
	t.Parallel()

	cases := []struct {
		family   string
		edgeType string
	}{
		{family: "vpc_lateral_reachability", edgeType: "CAN_REACH_LATERALLY"},
		{family: "ec2_uses_profile", edgeType: "USES_PROFILE"},
		{family: "iam_instance_profile_role", edgeType: "HAS_ROLE"},
		{family: "s3_external_principal_grant", edgeType: "GRANTS_ACCESS_TO"},
		{family: "s3_logs_to", edgeType: "LOGS_TO"},
	}
	for _, tc := range cases {
		t.Run(tc.family, func(t *testing.T) {
			t.Parallel()
			got, ok := SingleTypeMaterializedEdgeTypes(tc.family)
			if !ok {
				t.Fatalf("SingleTypeMaterializedEdgeTypes(%q) reported ok=false", tc.family)
			}
			if _, exists := got[tc.edgeType]; !exists {
				t.Fatalf("SingleTypeMaterializedEdgeTypes(%q) = %v, missing %q", tc.family, got, tc.edgeType)
			}
			entry := singleTypeMaterializedEdgeFamilies[tc.family]
			if entry.RetractCypher == "" || entry.IdentityCypher == "" {
				t.Fatalf("family %q missing RetractCypher or IdentityCypher", tc.family)
			}
		})
	}
	if _, ok := SingleTypeMaterializedEdgeTypes("unified_logs_to"); ok {
		t.Fatal("SingleTypeMaterializedEdgeTypes(\"unified_logs_to\") reported ok=true, want false after migration into s3_logs_to")
	}
}

// TestIAMCanAssumeFamilyUsesGenericEdgeCypher pins the Wave 0B cutover: the
// iam_can_assume family identity and retract templates now come from
// GenericEdgeWriter, not the retired CanonicalIAMCanAssumeEdgeUpsertCypherFormat.
// The identity is the writer_key-keyed MERGE the pack runs, so a Tier-3
// reducer plugin's CAN_ASSUME edge on the same pair stays a separate
// relationship and the expected-edge loader resolves the right identity.
func TestIAMCanAssumeFamilyUsesGenericEdgeCypher(t *testing.T) {
	t.Parallel()

	got, ok := SingleTypeMaterializedEdgeTypes("iam_can_assume")
	if !ok {
		t.Fatal("iam_can_assume is not registered")
	}
	if _, exists := got["CAN_ASSUME"]; !exists {
		t.Fatalf("SingleTypeMaterializedEdgeTypes(iam_can_assume) = %v, missing CAN_ASSUME", got)
	}

	entry := singleTypeMaterializedEdgeFamilies["iam_can_assume"]
	wantIdentity := mustGenericEdgeUpsertSpecCypher(generic.EdgeWriteSpec{
		SourceLabel: "CloudResource", TargetLabel: "CloudResource",
		SourceIdentityKeys: []string{"uid"}, TargetIdentityKeys: []string{"uid"},
		EdgeType: "CAN_ASSUME", RelationshipIdentityKeys: []string{"writer_key"},
	})
	if !strings.Contains(wantIdentity, "MERGE (source)-[rel:CAN_ASSUME {writer_key: row.writer_key}]->(target)") {
		t.Fatalf("keyed generic upsert does not MERGE on writer_key:\n%s", wantIdentity)
	}
	identity, err := MaterializedEdgeIdentityProperties("iam_can_assume")
	if err != nil {
		t.Fatalf("MaterializedEdgeIdentityProperties(iam_can_assume): %v", err)
	}
	if got := identity["CAN_ASSUME"]; len(got) != 1 || got[0] != "writer_key" {
		t.Fatalf("identity = %v, want CAN_ASSUME: [writer_key]", identity)
	}
	wantRetract := mustGenericEdgeRetractCypher("CloudResource", "CloudResource", "CAN_ASSUME", "iam_can_assume")
	if entry.IdentityCypher != wantIdentity {
		t.Fatalf("iam_can_assume IdentityCypher =\n%s\nwant generic upsert:\n%s", entry.IdentityCypher, wantIdentity)
	}
	if entry.RetractCypher != wantRetract {
		t.Fatalf("iam_can_assume RetractCypher =\n%s\nwant generic retract:\n%s", entry.RetractCypher, wantRetract)
	}
	if strings.Contains(entry.IdentityCypher, "CanonicalIAMCanAssume") || strings.Contains(entry.RetractCypher, "IAMCanAssume") {
		t.Fatal("iam_can_assume still holds the retired bespoke IAMCanAssume Cypher")
	}
}
