// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"encoding/json"
	"errors"
	"math/rand"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu-sdk/reducer"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

func testPlanConfig() planConfig {
	return planConfig{
		Producer:     producerIdent{ID: testProducer, Version: testVersion},
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
	}
}

func TestBuildPlanFencesNodeUpsertWithHostOwnedProvenance(t *testing.T) {
	t.Parallel()
	plan, err := buildPlan(testPlanConfig(), []reducer.Intent{workloadNode("k1", "wl-1")})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.NodeUpserts) != 1 {
		t.Fatalf("node upserts = %d, want 1", len(plan.NodeUpserts))
	}
	batch := plan.NodeUpserts[0]
	if batch.Spec.Label != "Workload" || !reflect.DeepEqual(batch.Spec.IdentityKeys, []string{"id"}) ||
		!reflect.DeepEqual(batch.Spec.Properties, []string{"tier"}) || !batch.Spec.PreserveForeignOwner {
		t.Fatalf("spec = %+v", batch.Spec)
	}
	want := generic.Provenance{
		ScopeID: "scope-1", GenerationID: "gen-1", EvidenceSource: "reducer/plugin/dev.acme.widgets",
		TruthLevel: generic.TruthLevelDerived, RulePack: testProducer, RulePackVersion: testVersion,
	}
	if batch.Prov != want {
		t.Fatalf("provenance = %+v, want %+v", batch.Prov, want)
	}
	if !reflect.DeepEqual(batch.Rows, []map[string]any{{"id": "wl-1", "tier": "gold"}}) {
		t.Fatalf("rows = %+v", batch.Rows)
	}
}

func TestBuildPlanNodeRetractIsIdentityKeyedAndFenced(t *testing.T) {
	t.Parallel()
	plan, err := buildPlan(testPlanConfig(), []reducer.Intent{workloadRetract("k1", "wl-1")})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.NodeRetracts) != 1 || len(plan.NodeUpserts) != 0 {
		t.Fatalf("plan = %+v", plan)
	}
	spec := plan.NodeRetracts[0].Spec
	if spec.Label != "Workload" || !reflect.DeepEqual(spec.IdentityKeys, []string{"id"}) ||
		!reflect.DeepEqual(spec.ScopeIDs, []string{"scope-1"}) || spec.EvidenceSource != "reducer/plugin/dev.acme.widgets" ||
		spec.RulePack != testProducer || !spec.OrphanOnly || spec.GenerationID != "gen-1" {
		t.Fatalf("retract spec = %+v", spec)
	}
	if !reflect.DeepEqual(plan.NodeRetracts[0].Rows, []map[string]any{{"id": "wl-1"}}) {
		t.Fatalf("rows = %+v", plan.NodeRetracts[0].Rows)
	}
}

func TestBuildPlanEdgeUpsertAndRetract(t *testing.T) {
	t.Parallel()
	plan, err := buildPlan(testPlanConfig(), []reducer.Intent{
		dependsEdge("e1", "a", "b"), dependsRetract("e2", "c", "d"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.EdgeUpserts) != 1 || len(plan.EdgeRetracts) != 1 {
		t.Fatalf("plan = %+v", plan)
	}
	up := plan.EdgeUpserts[0]
	if up.Spec.EdgeType != "DEPENDS_ON" || up.Spec.SourceLabel != "Workload" || up.Spec.TargetLabel != "Workload" ||
		!reflect.DeepEqual(up.Spec.SourceIdentityKeys, []string{"id"}) {
		t.Fatalf("edge spec = %+v", up.Spec)
	}
	if !reflect.DeepEqual(up.Rows, []map[string]any{{"source_id": "a", "target_id": "b", WriterKeyProperty: "reducer/plugin/" + testProducer}}) {
		t.Fatalf("edge rows = %+v", up.Rows)
	}
	// The relationship MERGE keys on the host-owned writer key, so a core
	// writer's edge between the same endpoints stays a separate relationship.
	if !reflect.DeepEqual(up.Spec.RelationshipIdentityKeys, []string{WriterKeyProperty}) {
		t.Fatalf("relationship identity keys = %v, want [%s]", up.Spec.RelationshipIdentityKeys, WriterKeyProperty)
	}
	if !up.Spec.PreserveForeignOwner {
		t.Fatal("an edge upsert must preserve a foreign-owned relationship")
	}
	re := plan.EdgeRetracts[0]
	if !reflect.DeepEqual(re.Spec.SourceIdentityKeys, []string{"id"}) || !reflect.DeepEqual(re.Spec.TargetIdentityKeys, []string{"id"}) ||
		re.Spec.EdgeType != "DEPENDS_ON" || re.Spec.EvidenceSource != "reducer/plugin/dev.acme.widgets" ||
		!reflect.DeepEqual(re.Spec.ScopeIDs, []string{"scope-1"}) || re.Spec.RulePack != testProducer {
		t.Fatalf("edge retract = %+v", re)
	}
	if !reflect.DeepEqual(re.Rows, []map[string]any{{"source_id": "c", "target_id": "d"}}) {
		t.Fatalf("edge retract rows = %+v", re.Rows)
	}
}

// A retract names one exact edge. Retracting c->d and c->e while upserting
// c->f from the same source must all be admitted, and the retract rows must
// name exactly the two pairs so no sibling edge can be reached.
func TestBuildPlanEdgeRetractIsExactPerPair(t *testing.T) {
	t.Parallel()
	plan, err := buildPlan(testPlanConfig(), []reducer.Intent{
		dependsRetract("r1", "c", "d"), dependsRetract("r2", "c", "e"), dependsEdge("u1", "c", "f"),
	})
	if err != nil {
		t.Fatalf("sibling retracts and an upsert from one source must be admitted: %v", err)
	}
	if len(plan.EdgeRetracts) != 1 {
		t.Fatalf("retract batches = %d, want 1", len(plan.EdgeRetracts))
	}
	want := []map[string]any{{"source_id": "c", "target_id": "d"}, {"source_id": "c", "target_id": "e"}}
	if !reflect.DeepEqual(plan.EdgeRetracts[0].Rows, want) {
		t.Fatalf("rows = %+v, want exactly the two named pairs", plan.EdgeRetracts[0].Rows)
	}
}

func TestBuildPlanIsOrderIndependent(t *testing.T) {
	t.Parallel()
	intents := []reducer.Intent{
		workloadNode("n1", "a"), workloadNode("n2", "b"), workloadRetract("n3", "c"),
		dependsEdge("e1", "a", "b"), dependsRetract("e2", "x", "y"),
		namespacedNode("m1", "w"), staleFinding("f1", "a"),
	}
	want, err := buildPlan(testPlanConfig(), intents)
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(7))
	for i := 0; i < 25; i++ {
		shuffled := append([]reducer.Intent(nil), intents...)
		rng.Shuffle(len(shuffled), func(a, b int) { shuffled[a], shuffled[b] = shuffled[b], shuffled[a] })
		got, err := buildPlan(testPlanConfig(), shuffled)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("permutation %d changed the plan:\n got %+v\nwant %+v", i, got, want)
		}
	}
}

func TestBuildPlanNamespacedAndFindingsAreAdmissionOnly(t *testing.T) {
	t.Parallel()
	plan, err := buildPlan(testPlanConfig(), []reducer.Intent{
		namespacedNode("m1", "w"), staleFinding("f1", "a"), workloadNode("n1", "a"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.NodeUpserts) != 1 {
		t.Fatalf("only the core node should route: %+v", plan)
	}
	want := map[unroutedKey]int{
		{reducer.IntentNode, SurfaceNamespaced}:    1,
		{reducer.IntentFinding, SurfaceNamespaced}: 1,
	}
	if !reflect.DeepEqual(plan.Unrouted, want) {
		t.Fatalf("unrouted = %+v, want %+v", plan.Unrouted, want)
	}
	if plan.Admitted != 3 {
		t.Fatalf("admitted = %d, want 3", plan.Admitted)
	}
}

func TestBuildPlanRefusals(t *testing.T) {
	t.Parallel()
	badProp := workloadNode("p1", "a")
	badProp.Properties = map[string]any{"scope_id": "spoofed"}
	nested := workloadNode("p2", "a")
	nested.Properties = map[string]any{"tier": map[string]any{"a": "b"}}
	identityProp := workloadNode("p3", "a")
	identityProp.Properties = map[string]any{"id": "other"}
	wrongKeys := workloadNode("p4", "a")
	wrongKeys.Identity = map[string]string{"name": "a"}
	notRegistered := workloadNode("p5", "a")
	notRegistered.Label = "Service"
	numeric := reducer.NodeIntent{
		Assertion: assertion("p6", reducer.OpUpsert, 0.9), Label: "Function",
		Identity: map[string]string{"name": "f", "path": "a.go", "line_number": "12"},
	}
	compositeSource := reducer.EdgeIntent{
		Assertion: assertion("p7", reducer.OpRetract, 0.9), RelType: "DEPENDS_ON",
		From: reducer.NodeRef{Label: "Function", Identity: map[string]string{"name": "f", "path": "a.go", "line_number": "1"}},
		To:   reducer.NodeRef{Label: "Workload", Identity: map[string]string{"id": "b"}},
	}
	for name, intent := range map[string]reducer.Intent{
		"provenance property name": badProp,
		"nested property value":    nested,
		"identity as property":     identityProp,
		"identity keys off schema": wrongKeys,
		"unregistered core label":  notRegistered,
		"numeric identity key":     numeric,
		"composite retract source": compositeSource,
	} {
		if _, err := buildPlan(testPlanConfig(), []reducer.Intent{intent}); !errors.Is(err, ErrAdmission) {
			t.Errorf("%s: err = %v, want ErrAdmission", name, err)
		}
	}
}

func TestBuildPlanRefusesPluginSuppliedWriterKey(t *testing.T) {
	t.Parallel()
	edge := dependsEdge("e1", "a", "b")
	edge.Properties = map[string]any{WriterKeyProperty: "core.pack"}
	if _, err := buildPlan(testPlanConfig(), []reducer.Intent{edge}); !errors.Is(err, ErrAdmission) {
		t.Fatalf("err = %v, want ErrAdmission: a plugin must not pick the owner key", err)
	}
	// Positive control: an ordinary edge property is admitted.
	edge.Properties = map[string]any{"weight": "high"}
	if _, err := buildPlan(testPlanConfig(), []reducer.Intent{edge}); err != nil {
		t.Fatalf("ordinary property: %v", err)
	}
}

func TestBuildPlanCollisions(t *testing.T) {
	t.Parallel()
	tests := map[string][]reducer.Intent{
		"two upserts of one node":        {workloadNode("a", "x"), workloadNode("b", "x")},
		"upsert and retract of one node": {workloadNode("a", "x"), workloadRetract("b", "x")},
		"two upserts of one edge":        {dependsEdge("a", "x", "y"), dependsEdge("b", "x", "y")},
		"upsert and retract of one edge": {dependsEdge("a", "x", "y"), dependsRetract("b", "x", "y")},
		"two retracts of one edge":       {dependsRetract("a", "x", "y"), dependsRetract("b", "x", "y")},
	}
	for name, intents := range tests {
		if _, err := buildPlan(testPlanConfig(), intents); !errors.Is(err, ErrIntentCollision) {
			t.Errorf("%s: err = %v, want ErrIntentCollision", name, err)
		}
	}
	if _, err := buildPlan(testPlanConfig(), []reducer.Intent{workloadNode("a", "x"), workloadNode("a", "y")}); !errors.Is(err, ErrProtocol) {
		t.Errorf("duplicate idempotency key: want ErrProtocol, got %v", err)
	}
}

func TestTruthLevelBoundaryAndCeiling(t *testing.T) {
	t.Parallel()
	tests := []struct {
		confidence float64
		ceiling    generic.TruthLevel
		want       generic.TruthLevel
	}{
		{1, "", generic.TruthLevelDerived},
		{DerivedConfidenceFloor, "", generic.TruthLevelDerived},
		{0.7999999, "", generic.TruthLevelHeuristic},
		{0, "", generic.TruthLevelHeuristic},
		{1, generic.TruthLevelHeuristic, generic.TruthLevelHeuristic},
		{1, generic.TruthLevelDerived, generic.TruthLevelDerived},
	}
	for _, tt := range tests {
		if got := effectiveTruth(tt.confidence, tt.ceiling); got != tt.want {
			t.Errorf("effectiveTruth(%v, %q) = %q, want %q", tt.confidence, tt.ceiling, got, tt.want)
		}
	}
	if DerivedConfidenceFloor != 0.8 {
		t.Fatalf("derived floor = %v, want 0.8", DerivedConfidenceFloor)
	}
	cfg := testPlanConfig()
	cfg.Ceiling = generic.TruthLevelExact
	if _, err := buildPlan(cfg, []reducer.Intent{workloadNode("a", "x")}); !errors.Is(err, ErrConfig) {
		t.Fatalf("exact ceiling must be refused, got %v", err)
	}
}

func TestBuildPlanConvertsJSONNumbers(t *testing.T) {
	t.Parallel()
	node := workloadNode("a", "x")
	node.Properties = map[string]any{"replicas": json.Number("3"), "ratio": json.Number("0.5"), "tags": []any{"a", "b"}, "on": true}
	plan, err := buildPlan(testPlanConfig(), []reducer.Intent{node})
	if err != nil {
		t.Fatal(err)
	}
	row := plan.NodeUpserts[0].Rows[0]
	if row["replicas"] != int64(3) || row["ratio"] != 0.5 || row["on"] != true || !reflect.DeepEqual(row["tags"], []any{"a", "b"}) {
		t.Fatalf("row = %#v", row)
	}
}
