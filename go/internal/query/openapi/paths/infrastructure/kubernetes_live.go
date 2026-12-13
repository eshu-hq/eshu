// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infrastructure

// KubernetesLive is the OpenAPI path fragment documenting the live
// Kubernetes object routes: GET /api/v0/kubernetes/resources,
// /resources/summary, and /topology/{object_id}. openapi.Spec concatenates
// it into the published document; keep it in lockstep with the handlers in
// internal/query/kubernetes and docs/public/reference/http-api.md.
const KubernetesLive = `
    "/api/v0/kubernetes/resources": {
      "get": {
        "tags": ["kubernetes"],
        "summary": "List live Kubernetes resources",
        "description": "Lists live Kubernetes objects from the kubernetes_live_objects_current read model in (cluster_id, namespace, kind, name, object_id) order. Pages with an opaque cursor bound to the filters; a cursor replayed with different filters is a 400. Scoped tokens read only rows whose scope is in the caller's granted repositories/ingestion scopes; a scoped caller with no grants receives an empty result without a backend read.",
        "operationId": "listKubernetesResources",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "cluster_id", "in": "query", "schema": {"type": "string"}, "description": "Cluster ID of the live objects."},
          {"name": "namespace", "in": "query", "schema": {"type": "string"}, "description": "Kubernetes namespace."},
          {"name": "kind", "in": "query", "schema": {"type": "string"}, "description": "Kubernetes kind such as Deployment, Pod, Service, or Ingress."},
          {"name": "q", "in": "query", "schema": {"type": "string"}, "description": "Case-insensitive substring of the object name; at least 3 characters, at most 512 bytes."},
          {"name": "label", "in": "query", "schema": {"type": "string"}, "description": "One label selector in key=value form; may be given once."},
          {"name": "image_ref", "in": "query", "schema": {"type": "string"}, "description": "Container image reference the object runs."},
          {"name": "service_account", "in": "query", "schema": {"type": "string"}, "description": "Service account the object runs as."},
          {"name": "node_name", "in": "query", "schema": {"type": "string"}, "description": "Node the object is scheduled on."},
          {"name": "workload_id", "in": "query", "schema": {"type": "string"}, "description": "Owning workload object ID."},
          {"name": "environment", "in": "query", "schema": {"type": "string"}, "description": "Environment the cluster belongs to."},
          {
            "name": "repo_id",
            "in": "query",
            "schema": {"type": "string"},
            "description": "Repository whose GitOps applications deploy the objects. Resolved through the graph (DEPLOYS_FROM applications and their SYNCS_RESOURCE workloads) to at most 500 exact (cluster_id, object_id) pairs within the caller's grant; a capped binding adds a repo_binding omission. A scoped caller with no grant on repo_id reads no binding: only rows whose own owning_repo_id matches are returned, and a repo_binding.not_granted omission is added."
          },
          {"name": "cursor", "in": "query", "schema": {"type": "string"}, "description": "next_cursor from a truncated page."},
          {"name": "limit", "in": "query", "schema": {"type": "integer", "minimum": 1, "maximum": 200}, "description": "Page size; a value outside 1-200 is a 400, not a clamp.", "required": true},
          {"name": "offset", "in": "query", "schema": {"type": "integer", "minimum": 0, "maximum": 10000, "default": 0}, "description": "Zero-based bucket offset; a value outside 0-10000 is a 400, not a clamp."}
        ],
        "responses": {
          "200": {
            "description": "Live Kubernetes resources",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "resources": {
                      "type": "array",
                      "items": {
                        "type": "object",
                        "description": "One kubernetes_live_objects_current row, emitted as kubernetes.ResourceRow.",
                        "properties": {
                          "object_id": {"type": "string", "description": "Live object identity emitted by the Kubernetes live collector; equals the graph node uid."},
                          "cluster_id": {"type": "string", "description": "Cluster the object was observed in."},
                          "namespace": {"type": "string", "description": "Kubernetes namespace; empty for cluster-scoped kinds."},
                          "kind": {"type": "string", "description": "Kubernetes kind."},
                          "api_version": {"type": "string", "description": "Kubernetes API version."},
                          "name": {"type": "string", "description": "Object name."},
                          "labels": {"type": "object", "additionalProperties": {"type": "string"}, "description": "Object labels."},
                          "desired_replicas": {"type": "integer", "nullable": true, "description": "Desired replicas for scalable kinds; null otherwise."},
                          "ready_replicas": {"type": "integer", "nullable": true, "description": "Ready replicas for scalable kinds; null otherwise."},
                          "pod_phase": {"type": "string", "description": "Pod phase for Pod objects."},
                          "images": {"type": "array", "items": {"type": "string"}, "description": "Container image references."},
                          "service_account": {"type": "string", "description": "Service account."},
                          "node_name": {"type": "string", "description": "Scheduled node."},
                          "hostnames": {"type": "array", "items": {"type": "string"}, "description": "Ingress or route hostnames."},
                          "lb_hostnames": {"type": "array", "items": {"type": "string"}, "description": "Load balancer hostnames."},
                          "owning_repo_id": {"type": "string", "description": "Owning repository ID when the collector recorded one."},
                          "workload_id": {"type": "string", "description": "Owning workload object ID."},
                          "argocd_app": {"type": "string", "description": "Argo CD application tracking the object."},
                          "observed_at": {"type": "string", "format": "date-time", "description": "When the live collector last observed the object."}
                        },
                        "required": ["object_id", "cluster_id", "kind", "name", "observed_at"]
                      },
                      "description": "Page of live objects."
                    },
                    "count": {"type": "integer", "description": "Rows in this page."},
                    "limit": {"type": "integer", "description": "Echo of the page size."},
                    "truncated": {"type": "boolean", "description": "True when more rows exist past this page."},
                    "next_cursor": {"type": "string", "description": "Opaque cursor for the next page; present only when truncated."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by kubernetes.ListResourcesResult.Pagination."}
                  },
                  "required": ["resources", "count", "limit", "truncated", "pagination"]
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "501": {"$ref": "#/components/responses/NotImplemented"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },
    "/api/v0/kubernetes/resources/summary": {
      "get": {
        "tags": ["kubernetes"],
        "summary": "Count live Kubernetes resources",
        "description": "Counts live Kubernetes objects grouped by one allowlisted column, in bucket value order. total_buckets and total_objects cover every matched bucket, including buckets past the page. Truth freshness is the newest observed_at among the counted rows. Scoped tokens read only rows whose scope is in the caller's granted repositories/ingestion scopes; a scoped caller with no grants receives an empty result without a backend read.",
        "operationId": "countKubernetesResources",
        "x-scoped-token-support": true,
        "parameters": [
          {
            "name": "group_by",
            "in": "query",
            "schema": {"type": "string", "enum": ["cluster", "namespace", "kind", "environment", "node_instance_type"]},
            "description": "Column to count by.",
            "required": true
          },
          {"name": "cluster_id", "in": "query", "schema": {"type": "string"}, "description": "Cluster ID of the live objects."},
          {"name": "namespace", "in": "query", "schema": {"type": "string"}, "description": "Kubernetes namespace."},
          {"name": "kind", "in": "query", "schema": {"type": "string"}, "description": "Kubernetes kind such as Deployment, Pod, Service, or Ingress."},
          {"name": "q", "in": "query", "schema": {"type": "string"}, "description": "Case-insensitive substring of the object name; at least 3 characters, at most 512 bytes."},
          {"name": "label", "in": "query", "schema": {"type": "string"}, "description": "One label selector in key=value form; may be given once."},
          {"name": "image_ref", "in": "query", "schema": {"type": "string"}, "description": "Container image reference the object runs."},
          {"name": "service_account", "in": "query", "schema": {"type": "string"}, "description": "Service account the object runs as."},
          {"name": "node_name", "in": "query", "schema": {"type": "string"}, "description": "Node the object is scheduled on."},
          {"name": "workload_id", "in": "query", "schema": {"type": "string"}, "description": "Owning workload object ID."},
          {"name": "environment", "in": "query", "schema": {"type": "string"}, "description": "Environment the cluster belongs to."},
          {
            "name": "repo_id",
            "in": "query",
            "schema": {"type": "string"},
            "description": "Repository whose GitOps applications deploy the objects. Resolved through the graph (DEPLOYS_FROM applications and their SYNCS_RESOURCE workloads) to at most 500 exact (cluster_id, object_id) pairs within the caller's grant; a capped binding adds a repo_binding omission. A scoped caller with no grant on repo_id reads no binding: only rows whose own owning_repo_id matches are returned, and a repo_binding.not_granted omission is added."
          },
          {"name": "limit", "in": "query", "schema": {"type": "integer", "minimum": 1, "maximum": 200}, "description": "Page size; a value outside 1-200 is a 400, not a clamp.", "required": true},
          {"name": "offset", "in": "query", "schema": {"type": "integer", "minimum": 0, "maximum": 10000, "default": 0}, "description": "Zero-based bucket offset; a value outside 0-10000 is a 400, not a clamp."}
        ],
        "responses": {
          "200": {
            "description": "Grouped live Kubernetes resource counts",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "group_by": {"type": "string", "description": "Echo of the grouping column."},
                    "buckets": {
                      "type": "array",
                      "items": {
                        "type": "object",
                        "description": "One grouped count, emitted as kubernetes.ResourceSummaryBucket.",
                        "properties": {
                          "value": {"type": "string", "description": "Group value; empty string is the unbound bucket."},
                          "count": {"type": "integer", "description": "Live objects in the bucket."},
                          "latest_observed_at": {"type": "string", "format": "date-time", "description": "Newest observation in the bucket."},
                          "earliest_observed_at": {"type": "string", "format": "date-time", "description": "Oldest observation in the bucket."}
                        },
                        "required": ["value", "count", "latest_observed_at", "earliest_observed_at"]
                      },
                      "description": "Page of grouped counts."
                    },
                    "count": {"type": "integer", "description": "Buckets in this page."},
                    "total_buckets": {"type": "integer", "description": "Buckets the filter matched."},
                    "total_objects": {"type": "integer", "description": "Live objects the filter matched."},
                    "limit": {"type": "integer", "description": "Echo of the bucket page size."},
                    "offset": {"type": "integer", "description": "Echo of the zero-based bucket offset."},
                    "truncated": {"type": "boolean", "description": "True when more buckets exist past this page."},
                    "next_offset": {"type": "integer", "description": "Zero-based bucket offset for the next page; present only when truncated."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by kubernetes.ResourceSummaryResult.Pagination."}
                  },
                  "required": ["group_by", "buckets", "count", "total_buckets", "total_objects", "limit", "offset", "truncated", "pagination"]
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "501": {"$ref": "#/components/responses/NotImplemented"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },
    "/api/v0/kubernetes/topology/{object_id}": {
      "get": {
        "tags": ["kubernetes"],
        "summary": "Get live Kubernetes topology",
        "description": "Returns the bounded graph neighborhood of one live Kubernetes object. The anchor is the live row; neighbors come from uid-anchored reads of the materialized Kubernetes topology graph in six sections (ownership, traffic, compute, storage, secret_iam, gitops_code), each capped at section_limit with its truncation and grant filtering reported as omissions. A kind with no graph label returns the anchor, empty sections, and a graph omission. An object_id seen in more than one cluster without cluster_id is a 409. Scoped tokens see the anchor only when its scope is granted (404 otherwise) and only granted neighbors.",
        "operationId": "getKubernetesTopology",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "object_id", "in": "path", "required": true, "schema": {"type": "string"}, "description": "Live object ID, path-escaped."},
          {"name": "cluster_id", "in": "query", "schema": {"type": "string"}, "description": "Cluster ID; required when the object ID exists in more than one cluster."},
          {"name": "limit", "in": "query", "schema": {"type": "integer", "minimum": 1, "maximum": 100, "default": 25}, "description": "Neighbor cap per section (1-100, default 25); a value outside 1-100 is a 400."},
          {"name": "offset", "in": "query", "schema": {"type": "integer", "minimum": 0, "maximum": 1000, "default": 0}, "description": "Zero-based neighbor offset per section (0-1000, default 0); a value outside 0-1000 is a 400."}
        ],
        "responses": {
          "200": {
            "description": "Live Kubernetes topology",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "anchor": {
                      "type": "object",
                      "description": "One kubernetes_live_objects_current row, emitted as kubernetes.ResourceRow.",
                      "properties": {
                        "object_id": {"type": "string", "description": "Live object identity emitted by the Kubernetes live collector; equals the graph node uid."},
                        "cluster_id": {"type": "string", "description": "Cluster the object was observed in."},
                        "namespace": {"type": "string", "description": "Kubernetes namespace; empty for cluster-scoped kinds."},
                        "kind": {"type": "string", "description": "Kubernetes kind."},
                        "api_version": {"type": "string", "description": "Kubernetes API version."},
                        "name": {"type": "string", "description": "Object name."},
                        "labels": {"type": "object", "additionalProperties": {"type": "string"}, "description": "Object labels."},
                        "desired_replicas": {"type": "integer", "nullable": true, "description": "Desired replicas for scalable kinds; null otherwise."},
                        "ready_replicas": {"type": "integer", "nullable": true, "description": "Ready replicas for scalable kinds; null otherwise."},
                        "pod_phase": {"type": "string", "description": "Pod phase for Pod objects."},
                        "images": {"type": "array", "items": {"type": "string"}, "description": "Container image references."},
                        "service_account": {"type": "string", "description": "Service account."},
                        "node_name": {"type": "string", "description": "Scheduled node."},
                        "hostnames": {"type": "array", "items": {"type": "string"}, "description": "Ingress or route hostnames."},
                        "lb_hostnames": {"type": "array", "items": {"type": "string"}, "description": "Load balancer hostnames."},
                        "owning_repo_id": {"type": "string", "description": "Owning repository ID when the collector recorded one."},
                        "workload_id": {"type": "string", "description": "Owning workload object ID."},
                        "argocd_app": {"type": "string", "description": "Argo CD application tracking the object."},
                        "observed_at": {"type": "string", "format": "date-time", "description": "When the live collector last observed the object."}
                      },
                      "required": ["object_id", "cluster_id", "kind", "name", "observed_at"]
                    },
                    "graph_label": {"type": "string", "description": "Graph label the anchor maps to; empty when the kind has no graph label."},
                    "sections": {
                      "type": "object",
                      "additionalProperties": {
                        "type": "object",
                        "description": "One bounded section, emitted as kubernetes.TopologySection.",
                        "properties": {
                          "neighbors": {
                            "type": "array",
                            "items": {
                              "type": "object",
                              "description": "One neighbor hop, emitted as kubernetes.TopologyNeighbor.",
                              "properties": {
                                "path": {"type": "array", "items": {"type": "string"}, "description": "Edge types from the anchor to the neighbor; a leading ~ marks an inbound edge."},
                                "label": {"type": "string", "description": "Graph label of the neighbor."},
                                "id": {"type": "string", "description": "Neighbor identity."},
                                "name": {"type": "string", "description": "Neighbor name when known."},
                                "namespace": {"type": "string", "description": "Neighbor namespace when known."},
                                "cluster_id": {"type": "string", "description": "Neighbor cluster when known."},
                                "resource_type": {"type": "string", "description": "Neighbor resource type when known."},
                                "evidence_source": {"type": "string", "description": "Evidence source recorded on the edge."},
                                "resolution_method": {"type": "string", "description": "How the edge was resolved."}
                              },
                              "required": ["path", "label", "id", "evidence_source", "resolution_method"]
                            },
                            "description": "Neighbors in id order, capped at section_limit."
                          },
                          "count": {"type": "integer", "description": "Neighbors returned."},
                          "truncated": {"type": "boolean", "description": "True when the section hit section_limit."},
                          "grant_filtered": {"type": "integer", "description": "Exact count of distinct neighbors each of the section's hops withheld under the caller's grant, summed over those hops. Kubernetes neighbors are admitted by the edge or node scope, Repository by id, WorkloadInstance by repo_id or DEPLOYMENT_SOURCE, CloudResource by a granted WorkloadInstance USES owner, and DNSRecord by scope, owning repository or routed cloud owner. The grant applies before section_limit, so withheld neighbors never take a granted neighbor's place. Always 0 for an unscoped caller."}
                        },
                        "required": ["neighbors", "count", "truncated", "grant_filtered"]
                      },
                      "description": "Sections keyed by name."
                    },
                    "section_limit": {"type": "integer", "description": "Neighbor cap per section."},
                    "offset": {"type": "integer", "description": "Zero-based neighbor offset applied across sections."},
                    "truncated": {"type": "boolean", "description": "True when any section has neighbors past offset + section_limit."},
                    "next_offset": {"type": "integer", "description": "Zero-based neighbor offset for the next page when truncated and within the 1000 offset cap."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by kubernetes.TopologyResult.Pagination."}
                  },
                  "required": ["anchor", "graph_label", "sections", "section_limit", "offset", "truncated", "pagination"]
                }
              }
            }
          },
          "404": {"$ref": "#/components/responses/NotFound"},
          "409": {"$ref": "#/components/responses/Conflict"},
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "501": {"$ref": "#/components/responses/NotImplemented"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },
`
