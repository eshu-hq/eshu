// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetestools

import (
	"github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"
)

// liveFilterProperties are the filters list_kubernetes_resources and
// count_kubernetes_resources share with GET /api/v0/kubernetes/resources.
func liveFilterProperties() map[string]any {
	str := func(description string) map[string]any {
		return map[string]any{"type": "string", "description": description}
	}
	return map[string]any{
		"cluster_id":      str("Cluster ID of the live objects."),
		"namespace":       str("Kubernetes namespace."),
		"kind":            str("Kubernetes kind such as Deployment, Pod, Service, or Ingress."),
		"q":               str("Case-insensitive substring of the object name; at least 3 characters."),
		"label":           str("One label selector in key=value form."),
		"image_ref":       str("Container image reference the object runs."),
		"service_account": str("Service account the object runs as."),
		"node_name":       str("Node the object is scheduled on."),
		"workload_id":     str("Owning workload object ID."),
		"environment":     str("Environment the cluster belongs to."),
		"repo_id":         str("Repository whose GitOps applications deploy the objects; resolved through the graph."),
	}
}

func liveLimitProperty(description string) map[string]any {
	return map[string]any{
		"type":        "integer",
		"description": description,
		"default":     50,
		"minimum":     1,
		"maximum":     200,
	}
}

// liveTools returns the live Kubernetes object tools in registration order.
func liveTools() []toolcontract.ToolDefinition {
	listProps := liveFilterProperties()
	listProps["cursor"] = map[string]any{"type": "string", "description": "next_cursor from a truncated page; only valid with the same filters."}
	listProps["limit"] = liveLimitProperty("Maximum live objects to return.")

	countProps := liveFilterProperties()
	countProps["group_by"] = map[string]any{
		"type":        "string",
		"description": "Column to count live objects by.",
		"enum":        []string{"cluster", "namespace", "kind", "environment", "node_instance_type"},
	}
	countProps["limit"] = liveLimitProperty("Maximum buckets to return.")
	countProps["offset"] = map[string]any{
		"type":        "integer",
		"description": "Zero-based bucket offset for pagination.",
		"default":     0,
		"minimum":     0,
		"maximum":     10000,
	}

	return []toolcontract.ToolDefinition{
		{
			Name:        "list_kubernetes_resources",
			Description: "List live Kubernetes objects observed by the live collector, filtered by cluster, namespace, kind, name substring, label, image, service account, node, workload, environment, or deploying repository. Pages with an opaque cursor.",
			InputSchema: map[string]any{"type": "object", "properties": listProps},
		},
		{
			Name:        "count_kubernetes_resources",
			Description: "Count live Kubernetes objects grouped by cluster, namespace, kind, environment, or node instance type, with freshness from the latest observation.",
			InputSchema: map[string]any{"type": "object", "properties": countProps, "required": []string{"group_by"}},
		},
		{
			Name:        "get_kubernetes_topology",
			Description: "Get the bounded graph neighborhood of one live Kubernetes object: namespace, ownership, exposure, storage, secrets, and GitOps sections, each capped and grant-filtered.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"object_id":  map[string]any{"type": "string", "description": "Live object ID emitted by the Kubernetes live collector."},
					"cluster_id": map[string]any{"type": "string", "description": "Cluster ID; required when the object ID exists in more than one cluster."},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum neighbors to return per topology section.",
						"default":     25,
						"minimum":     1,
						"maximum":     100,
					},
					"offset": map[string]any{
						"type":        "integer",
						"description": "Zero-based neighbor offset applied across topology sections.",
						"default":     0,
						"minimum":     0,
						"maximum":     1000,
					},
				},
				"required": []string{"object_id"},
			},
		},
	}
}
