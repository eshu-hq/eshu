// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scope

import "slices"

// CompletionEdge is one producer-to-consumer fanout edge derived from the
// cross-scope dependency catalog.
type CompletionEdge[D ~string] struct {
	Producer D
	Consumer D
}

type rawDependency struct {
	consumer  string
	producers []string
}

var dependencyCatalogEntries = []rawDependency{
	{
		consumer:  "ci_cd_run_correlation",
		producers: []string{"container_image_identity"},
	},
	{
		consumer:  "supply_chain_impact",
		producers: []string{"container_image_identity", "ci_cd_run_correlation"},
	},
	{
		consumer: "code_value_flow_refresh",
		producers: []string{
			"workload_materialization",
			"workload_cloud_relationship_materialization",
			"iam_can_perform_materialization",
			"aws_resource_materialization",
			"code_function_summary",
		},
	},
	{
		consumer: "dns_record_materialization",
		producers: []string{
			"aws_resource_materialization",
			"gcp_resource_materialization",
			"cloudflare_resource_materialization",
		},
	},
	{
		consumer: "cloudflare_resource_materialization",
		producers: []string{
			"aws_resource_materialization",
			"gcp_resource_materialization",
		},
	},
	{
		consumer: "cloud_resource_ownership_correlation",
		producers: []string{
			"aws_resource_materialization",
			"container_image_identity",
			"ci_cd_run_correlation",
			"workload_materialization",
			"workload_cloud_relationship_materialization",
		},
	},
}

// CompletionEdges returns every producer-to-consumer completion edge in
// deterministic producer, then consumer, order.
func CompletionEdges[D ~string]() []CompletionEdge[D] {
	edges := make([]CompletionEdge[D], 0, len(dependencyCatalogEntries)*2)
	for _, entry := range dependencyCatalogEntries {
		for _, producer := range entry.producers {
			edges = append(edges, CompletionEdge[D]{
				Producer: D(producer),
				Consumer: D(entry.consumer),
			})
		}
	}
	slices.SortFunc(edges, func(left, right CompletionEdge[D]) int {
		if string(left.Producer) < string(right.Producer) {
			return -1
		}
		if left.Producer != right.Producer {
			return 1
		}
		if left.Consumer < right.Consumer {
			return -1
		}
		if left.Consumer > right.Consumer {
			return 1
		}
		return 0
	})
	return edges
}

var producerCollectorKinds = map[string]string{
	"container_image_identity": "oci_registry",
	"ci_cd_run_correlation":    "ci_cd_run",
}

// CollectorKindForProducerDomain maps a producer reducer domain to the
// collector kind whose ingestion scopes publish that domain's output.
func CollectorKindForProducerDomain[D ~string](producer D) (string, bool) {
	kind, ok := producerCollectorKinds[string(producer)]
	return kind, ok
}
