// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package posture

import (
	"context"
	"fmt"
	"testing"
)

// BenchmarkGraphECRRuntimeReader100Digests measures end-to-end chunked decode,
// deduplication, and sorting overhead for a full 100-digest compute-posture
// page (including a worst-case 50-workload shared base image).
func BenchmarkGraphECRRuntimeReader100Digests(b *testing.B) {
	digests := make([]string, ecrRuntimeDigestChunkSize)
	cloudRows := make([]map[string]any, 0, ecrRuntimeDigestChunkSize+50)
	k8sRows := make([]map[string]any, 0, ecrRuntimeDigestChunkSize)
	for i := range digests {
		d := fmt.Sprintf("sha256:%064x", i+1)
		digests[i] = d
		cloudRows = append(cloudRows, cloudRow("aws_ecs_task", fmt.Sprintf("ecs:task:%03d", i), d, "PUBLIC-VIA-LB+REACHABLE", []any{int64(443)}, "RUNNING"))
		k8sRows = append(k8sRows, map[string]any{
			"kind":                "WorkloadInstance",
			"workload_uid":        fmt.Sprintf("k8s:deploy:%03d", i),
			"image_digest":        d,
			"image_ref":           "",
			"exposure_tier":       "",
			"open_internet_ports": nil,
			"state":               "",
			"retracted":           false,
		})
	}
	for i := 0; i < 50; i++ {
		cloudRows = append(cloudRows, cloudRow("aws_lambda_function", fmt.Sprintf("lambda:shared:%02d", i), digests[0], "PRIVATE", nil, "Active"))
	}
	graph := &fakeGraphQuery{rows: func(cypher string) ([]map[string]any, error) {
		if len(cypher) > 0 && cypher == ecrRuntimeCloudCypher {
			return cloudRows, nil
		}
		return k8sRows, nil
	}}
	reader := NewGraphECRRuntimeReferenceReader(graph, nil)
	ctx := context.Background()
	scopes := []string{"scope-a", "scope-b"}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		graph.calls = graph.calls[:0]
		got, err := reader.ListECRRuntimeReferences(ctx, scopes, digests)
		if err != nil {
			b.Fatalf("ListECRRuntimeReferences: %v", err)
		}
		if len(got) != ecrRuntimeDigestChunkSize {
			b.Fatalf("len(got) = %d, want %d", len(got), ecrRuntimeDigestChunkSize)
		}
	}
}
