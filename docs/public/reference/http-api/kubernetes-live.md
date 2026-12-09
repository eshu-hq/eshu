<!-- docs-catalog
title: Live Kubernetes resource routes
description: Reference for the live Kubernetes object list, grouped count, and bounded topology routes.
type: reference
audience: practitioner, operator
entrypoint: false
landing: false
-->

# Live Kubernetes Resource Routes

These routes read the live Kubernetes objects the Kubernetes live collector
observed. Rows come from the `kubernetes_live_objects_current` read model
(one row per `(cluster_id, object_id)`). The topology route adds a bounded
neighborhood from the materialized Kubernetes graph.

| Route | MCP tool | Answers |
| --- | --- | --- |
| `GET /api/v0/kubernetes/resources` | `list_kubernetes_resources` | A page of live objects |
| `GET /api/v0/kubernetes/resources/summary` | `count_kubernetes_resources` | Live object counts grouped by one column |
| `GET /api/v0/kubernetes/topology/{object_id}` | `get_kubernetes_topology` | One object's bounded graph neighborhood |

The profile gates are the same for all three. A profile without the
capability answers `501`, and a server with no live object reader answers
`503`. Neither returns an empty page.

## Filters

The list and summary routes share these optional filters. Each value is at
most 512 bytes.

| Parameter | Matches |
| --- | --- |
| `cluster_id`, `namespace`, `kind` | Exact cluster, namespace, and kind |
| `q` | Case-insensitive substring of the object name, at least 3 characters |
| `label` | One `key=value` label selector, given once |
| `image_ref` | An image the object runs |
| `service_account`, `node_name`, `workload_id` | Exact service account, node, and owning workload |
| `environment` | The environment the cluster's namespace binds to |
| `repo_id` | Objects a repository deploys, resolved through the graph |

The collector does not record an owning repository, so `repo_id` is a
two-step read. The graph resolves the repository to the GitOps applications
that deploy from it (`DEPLOYS_FROM`) and the workloads those applications
sync (`SYNCS_RESOURCE`). That gives at most 500 exact
`(cluster_id, object_id)` pairs inside the caller's grant, which the live read
then filters. When the binding hits that cap, the truth envelope carries a
`repo_binding` omission. A scoped token with no grant on that repository reads
no binding: it gets only rows whose own `owning_repo_id` matches, and a
`repo_binding.not_granted` omission.
A server without a graph reader answers `503` for `repo_id`.

## List live resources

`GET /api/v0/kubernetes/resources` requires `limit` from 1 to 200. A value
outside that range is a `400`, not a clamp. Rows come back in
`(cluster_id, namespace, kind, name, object_id)` order.

Each row has `object_id`, `cluster_id`, `namespace`, `kind`, `api_version`,
`name`, `labels`, `desired_replicas`, `ready_replicas`, `pod_phase`,
`images`, `service_account`, `node_name`, `hostnames`, `lb_hostnames`,
`owning_repo_id`, `workload_id`, `argocd_app`, and `observed_at`.

When more rows exist, the response sets `truncated: true` and returns an
opaque `next_cursor`. The cursor is tied to the filters it was issued for. A
cursor replayed with different filters is a `400`.

## Count live resources

`GET /api/v0/kubernetes/resources/summary` requires `group_by` (`cluster`,
`namespace`, `kind`, `environment`, or `node_instance_type`) and `limit`
from 1 to 200 buckets. Buckets come in `value` order. An empty `value` is the
unbound bucket, for example namespaces with no environment binding.

`total_buckets` and `total_objects` count every bucket the filters matched,
including buckets past the page. The truth envelope's freshness is the
newest `observed_at` among the counted rows. With no matching rows, the
freshness state is `unavailable`.

## Read one object's topology

`GET /api/v0/kubernetes/topology/{object_id}` finds the live row first, then
reads the graph node whose `uid` equals that `object_id`. Path-escape the
object id. Pass `cluster_id` when the same object id exists in more than one
cluster; without it, such an id answers `409`.

The response has the `anchor` row, the `graph_label` it maps to, and six
sections: `ownership`, `traffic`, `compute`, `storage`, `secret_iam`, and
`gitops_code`. Each section holds at most 25 neighbors (`section_limit`).
Each neighbor records its edge `path`, `evidence_source`, and
`resolution_method`.

The truth envelope names any section that hit the cap. It also names any
section that withheld neighbors outside the caller's grant
(`<section>.grant_filtered`). The section's `grant_filtered` field is the
exact count of distinct neighbors each hop withheld, summed over the
section's hops. The grant applies before the
section cap, so a withheld neighbor never takes a granted neighbor's place. A kind with no graph label, such as ConfigMap,
returns the anchor, empty sections, and a `graph` omission.

## Live objects on other answers

Four other answers attach a bounded `live_kubernetes` block (at most 25
objects, grant-filtered, same row shape as the list route):

| Answer | Key |
| --- | --- |
| `trace_repo_to_infrastructure` | the repository's GitOps binding; always present, with a `status` |
| `get_service_story` | the service's repository binding; present when objects are bound or the read failed |
| `investigate_resource`, `trace_resource_to_code` | the `BACKED_BY`, `EXPOSED_VIA` or `READS_REMOTE_SECRET` bridge to a resolved CloudResource or DNSRecord; present when objects are bound or the read failed |

A failed live read never fails the parent answer; the block reports
`read_failed`.

## Scoped tokens

A scoped token reads only rows whose ingestion scope is in its granted
repositories or scopes. A token with no grants gets an empty result with no
backend read. On the topology route, an anchor outside the grant answers
`404`. Neighbors follow their own ownership: Kubernetes neighbors by the
edge or node scope, a repository by its id, a workload instance by its
repository or deployment source, a cloud resource only through a workload
instance in a granted repository that uses it, and a DNS record by its
scope, owning repository, or routed cloud owner. A token holding only a
cloud collector's scope does not see cloud resources on this route. Withheld
neighbors are counted in `grant_filtered`.
