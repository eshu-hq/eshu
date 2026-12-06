// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rows

import (
	"reflect"
	"testing"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

func TestGraphNodeFromValueAndSlice(t *testing.T) {
	t.Parallel()

	driverNode := neo4jdriver.Node{
		ElementId: "node-1",
		Labels:    []string{"Function"},
		Props:     map[string]any{"id": "e1", "name": "run"},
	}

	for _, tc := range []struct {
		name  string
		input any
		want  bool
	}{
		{name: "value", input: driverNode, want: true},
		{name: "pointer", input: &driverNode, want: true},
		{name: "nil pointer", input: (*neo4jdriver.Node)(nil), want: false},
		{name: "map fallback not driver node", input: map[string]any{"id": "e1"}, want: false},
	} {
		got, ok := GraphNodeFromValue(tc.input)
		if ok != tc.want {
			t.Fatalf("%s: ok = %t, want %t", tc.name, ok, tc.want)
		}
		if ok && (got.ElementID != "node-1" || !reflect.DeepEqual(got.Labels, driverNode.Labels) || got.Props["id"] != "e1") {
			t.Fatalf("%s: got = %+v", tc.name, got)
		}
	}

	slice, ok := GraphNodeSlice([]neo4jdriver.Node{driverNode})
	if !ok || len(slice) != 1 {
		t.Fatalf("GraphNodeSlice(non-empty) = (%v, %t), want len 1 true", slice, ok)
	}
	emptySlice, ok := GraphNodeSlice([]neo4jdriver.Node{})
	if !ok || len(emptySlice) != 0 {
		t.Fatalf("GraphNodeSlice(empty) = (%v, %t), want len 0 true", emptySlice, ok)
	}
	if _, ok := GraphNodeSlice([]string{"not-nodes"}); ok {
		t.Fatal("GraphNodeSlice([]string) = true, want false")
	}
}

func TestGraphRelationshipAndPathFromValue(t *testing.T) {
	t.Parallel()

	rel := neo4jdriver.Relationship{
		ElementId:      "rel-1",
		StartElementId: "node-a",
		EndElementId:   "node-b",
		Type:           "CALLS",
		Props:          map[string]any{"confidence": 0.9},
	}
	for _, tc := range []struct {
		name  string
		input any
		want  bool
	}{
		{name: "value", input: rel, want: true},
		{name: "pointer", input: &rel, want: true},
		{name: "nil pointer", input: (*neo4jdriver.Relationship)(nil), want: false},
		{name: "string", input: "CALLS", want: false},
	} {
		got, ok := GraphRelationshipFromValue(tc.input)
		if ok != tc.want {
			t.Fatalf("%s: ok = %t, want %t", tc.name, ok, tc.want)
		}
		if ok && (got.Type != "CALLS" || got.StartElementID != "node-a" || got.EndElementID != "node-b" || got.Props["confidence"] != 0.9) {
			t.Fatalf("%s: got = %+v", tc.name, got)
		}
	}

	path := neo4jdriver.Path{
		Nodes:         []neo4jdriver.Node{{ElementId: "node-a", Labels: []string{"Service"}}},
		Relationships: []neo4jdriver.Relationship{rel},
	}
	for _, tc := range []struct {
		name  string
		input any
		want  bool
	}{
		{name: "value", input: path, want: true},
		{name: "pointer", input: &path, want: true},
		{name: "nil pointer", input: (*neo4jdriver.Path)(nil), want: false},
		{name: "int", input: 42, want: false},
	} {
		got, ok := GraphPathFromValue(tc.input)
		if ok != tc.want {
			t.Fatalf("%s: ok = %t, want %t", tc.name, ok, tc.want)
		}
		if ok && (len(got.Nodes) != 1 || len(got.Relationships) != 1 || got.Nodes[0].ElementID != "node-a") {
			t.Fatalf("%s: got = %+v", tc.name, got)
		}
	}
}

func TestGraphPathNodePropsAndRouteToCallerEntityFromChain(t *testing.T) {
	t.Parallel()

	if props, ok := GraphPathNodeProps(neo4jdriver.Node{Props: map[string]any{"k": "v"}}); !ok || props["k"] != "v" {
		t.Fatalf("GraphPathNodeProps(node) = (%v, %t)", props, ok)
	}
	if props, ok := GraphPathNodeProps(map[string]any{"properties": map[string]any{"k": "nested"}}); !ok || props["k"] != "nested" {
		t.Fatalf("GraphPathNodeProps(nested) = (%v, %t)", props, ok)
	}
	if _, ok := GraphPathNodeProps("bad"); ok {
		t.Fatal("GraphPathNodeProps(string) = true, want false")
	}

	got := RouteToCallerEntityFromChain([]any{
		neo4jdriver.Node{Props: map[string]any{"id": "first"}},
		neo4jdriver.Node{Props: map[string]any{"uid": "u2", "name": "fn", "relative_path": "a.go", "repo_id": "r1", "language": "go"}},
	})
	if got["entity_id"] != "u2" || got["file_path"] != "a.go" || got["name"] != "fn" {
		t.Fatalf("RouteToCallerEntityFromChain = %v", got)
	}
	if RouteToCallerEntityFromChain([]any{"bad"}) != nil {
		t.Fatal("RouteToCallerEntityFromChain(bad tail) != nil")
	}
}
