// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rows

import (
	"fmt"
	"testing"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

var (
	benchmarkGraphNodeSink  int
	benchmarkGraphSliceSink int
)

func benchmarkDriverNodes(count int) []neo4jdriver.Node {
	nodes := make([]neo4jdriver.Node, count)
	for i := range count {
		nodes[i] = neo4jdriver.Node{
			ElementId: fmt.Sprintf("4:bench-graph:%d", i),
			Labels:    []string{"Function", "CodeEntity"},
			Props: map[string]any{
				"id":          fmt.Sprintf("entity:fn_%04d", i),
				"uid":         fmt.Sprintf("uid:fn_%04d", i),
				"name":        fmt.Sprintf("handleRequest%04d", i),
				"repo_id":     "repository:eshu-core",
				"file_path":   fmt.Sprintf("go/internal/query/handler_%04d.go", i),
				"language":    "go",
				"docstring":   "Handles bounded graph query decoding.",
				"method_kind": "function",
				"start_line":  int64(10 + i),
				"end_line":    int64(42 + i),
			},
		}
	}
	return nodes
}

func benchmarkBoxedDriverNodes(nodes []neo4jdriver.Node) []any {
	boxed := make([]any, len(nodes))
	for i := range nodes {
		boxed[i] = nodes[i]
	}
	return boxed
}

func decodeDriverNodeDirect(raw any) int {
	var node neo4jdriver.Node
	switch value := raw.(type) {
	case neo4jdriver.Node:
		node = value
	case *neo4jdriver.Node:
		if value == nil {
			return 0
		}
		node = *value
	default:
		return 0
	}
	return len(node.ElementId) + len(node.Labels) + len(node.Props)
}

func decodeDriverNodeHelper(raw any) int {
	node, ok := GraphNodeFromValue(raw)
	if !ok {
		return 0
	}
	return len(node.ElementID) + len(node.Labels) + len(node.Props)
}

// BenchmarkGraphNodeFromValue compares direct neo4j.Node decoding (pre-helper
// baseline) against GraphNodeFromValue at single-node, pointer, and
// production-like batch cardinalities.
func BenchmarkGraphNodeFromValue(b *testing.B) {
	singleNode := benchmarkDriverNodes(1)[0]
	singleValue := any(singleNode)
	singlePtr := any(&singleNode)

	b.Run("nodes=1/value/direct", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		var sum int
		for range b.N {
			sum += decodeDriverNodeDirect(singleValue)
		}
		benchmarkGraphNodeSink = sum
	})

	b.Run("nodes=1/value/helper", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		var sum int
		for range b.N {
			sum += decodeDriverNodeHelper(singleValue)
		}
		benchmarkGraphNodeSink = sum
	})

	b.Run("nodes=1/pointer/direct", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		var sum int
		for range b.N {
			sum += decodeDriverNodeDirect(singlePtr)
		}
		benchmarkGraphNodeSink = sum
	})

	b.Run("nodes=1/pointer/helper", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		var sum int
		for range b.N {
			sum += decodeDriverNodeHelper(singlePtr)
		}
		benchmarkGraphNodeSink = sum
	})

	for _, count := range []int{100, 1000} {
		boxed := benchmarkBoxedDriverNodes(benchmarkDriverNodes(count))

		b.Run(fmt.Sprintf("nodes=%d/direct", count), func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			var sum int
			for range b.N {
				for _, raw := range boxed {
					sum += decodeDriverNodeDirect(raw)
				}
			}
			benchmarkGraphNodeSink = sum
		})

		b.Run(fmt.Sprintf("nodes=%d/helper", count), func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			var sum int
			for range b.N {
				for _, raw := range boxed {
					sum += decodeDriverNodeHelper(raw)
				}
			}
			benchmarkGraphNodeSink = sum
		})
	}
}

// BenchmarkGraphNodeSlice compares pre-extraction []neo4j.Node decoding
// patterns (direct slice iteration and boxed-slice conversion as previously
// used in exposure_path_mapping.go) against GraphNodeSlice + GraphNodeFromValue.
func BenchmarkGraphNodeSlice(b *testing.B) {
	for _, count := range []int{1, 100, 1000} {
		rawSlice := any(benchmarkDriverNodes(count))

		b.Run(fmt.Sprintf("nodes=%d/direct_iter", count), func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			var sum int
			for range b.N {
				nodes, ok := rawSlice.([]neo4jdriver.Node)
				if !ok {
					b.Fatal("expected []neo4j.Node")
				}
				for i := range nodes {
					sum += len(nodes[i].ElementId) + len(nodes[i].Labels) + len(nodes[i].Props)
				}
			}
			benchmarkGraphSliceSink = sum
		})

		b.Run(fmt.Sprintf("nodes=%d/direct_boxed_slice", count), func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			var sum int
			for range b.N {
				nodes, ok := rawSlice.([]neo4jdriver.Node)
				if !ok {
					b.Fatal("expected []neo4j.Node")
				}
				boxed := make([]any, len(nodes))
				for i := range nodes {
					boxed[i] = nodes[i]
				}
				for _, item := range boxed {
					sum += decodeDriverNodeDirect(item)
				}
			}
			benchmarkGraphSliceSink = sum
		})

		b.Run(fmt.Sprintf("nodes=%d/helper", count), func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			var sum int
			for range b.N {
				boxed, ok := GraphNodeSlice(rawSlice)
				if !ok {
					b.Fatal("expected GraphNodeSlice match")
				}
				for _, item := range boxed {
					sum += decodeDriverNodeHelper(item)
				}
			}
			benchmarkGraphSliceSink = sum
		})
	}
}
