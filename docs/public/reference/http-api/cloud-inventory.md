# Cloud Inventory And Resource Paging

## Cloud Inventory Readback

`GET /api/v0/cloud/inventory` (MCP `list_cloud_resource_inventory`) returns
reducer-owned canonical `reducer_cloud_resource_identity` rows (one per
`cloud_resource_uid`). It supports `provider` (`aws`, `gcp`, `azure`,
`cloudflare`), a scope selector, `management_origin` (`declared`, `applied`,
`observed`), `limit` (default `50`, max `200`), and `cursor`. Unknown `provider`
or `management_origin` returns `400 invalid_argument`; `local_lightweight`
returns `501 unsupported_capability`.

### Scope selectors and rollout disambiguation

- `scope_id`: exact canonical ingestion scope ID (one collector partition; takes
  precedence over account aliases).
- `account_id` (`provider=aws` or `cloudflare`), `project_id` (`provider=gcp`),
  `subscription_id` (`provider=azure`): resolves against the canonical payload's
  normalized `account_id` across every scope for that account. Supplying an
  alias without `provider` or with a mismatched `provider` returns
  `400 invalid_argument` to prevent cross-provider decimal collisions. GCP
  org/folder assets without a `projects/<id>` segment have no `account_id` and
  appear under unscoped `provider=gcp` reads only.
- **Rollout gap `warning_flags`:** on a zero-row account-alias read only, one
  bounded Postgres probe checks for pre-rollout rows without `account_id` and
  sets `warning_flags` to `account_alias_rollout_gap` (pre-rollout rows exist;
  re-admitted on next collector sync), `account_alias_rollout_gap_check_failed`
  (probe failed; empty result stands), or omits it (genuine empty result).

### Response fields and per-provider attributes

| Field | Description |
| --- | --- |
| `cloud_resource_uid` | Canonical shared identity key |
| `provider` | Normalized provider token (`aws`, `gcp`, `azure`, `cloudflare`) |
| `resource_type` | Provider resource type string |
| `management_origin` | Strongest contributing evidence layer (`declared`, `applied`, `observed`) |
| `scope_id`, `generation_id` | Admitting collector partition scope and evidence generation |
| `source_state` | Provider-neutral truth label derived from `management_origin` |
| `evidence` | Per-layer booleans: `declared`, `applied`, `observed` |
| `tag_value_fingerprints` | Optional keyed non-reversible tag value markers (never raw tag values) |
| `identity_policy_evidence` | Optional bounded Azure identity-policy rows (keyed fingerprints only; `identity_policy_evidence_truncated` if capped) |
| `resource_change_freshness` | Optional sanitized Azure Resource Graph change rows (no raw targets/actors) |
| `attributes` | Optional bounded provider-specific deployed-code/version attributes |

Per-provider `attributes` contract (never exposes credentials, secrets,
`cluster_arn`, `role_arn`, `kms_key_arn`, `network_interfaces`, `environment`,
`vpc_config`, container `name`/`runtime_id`, or raw Azure bags):

- **GCP:** redaction-safe scalar/string-array passthrough (for example BigQuery
  `table_type`, `schema_field_count`, `kms_key_name`, `clustering_fields`; VPC
  `routing_mode`, `auto_create_subnetworks`, `mtu`, `subnetwork_count`).
- **AWS:** closed allowlist: `task_definition_arn`, `image_uri`,
  `resolved_image_uri`, `code_sha256`, `package_type` (`Zip`/`Image`),
  `version`, `platform_version` (EKS cluster), `release_version` (EKS node
  group), `addon_version` (EKS add-on), `ami_id` (EC2), `runtime` (Lambda), and
  ECS `containers[]` reduced to `{image, image_digest}`. For
  `aws_appsync_graphql_api` only: `api_key_count` and `api_key_lifecycles`
  (`expires`/`deletes` timestamps only; API key IDs/descriptions are discarded
  and legacy `aws_appsync_api_key` rows are suppressed on read). For
  `aws_ec2_ami` only: creator-text `name` (see below; `description` is always
  dropped).
- **Azure:** closed allowlist is currently empty (no `attributes` surfaced yet).

### Lambda `code_sha256` and AMI `name` bounds

- **Zip-packaged Lambda (`package_type == "Zip"` with `code_sha256`):** includes
  `code_sha256_correlation: {"status": "uncorrelated", "truth_basis":
  "display_only_evidence", "unsupported_reason":
  "zip_code_sha256_no_ci_counterpart"}` because Eshu collects no matching hash
  of AWS's uploaded `.zip` bytes. Absent for `Image`-packaged Lambdas (which
  correlate to OCI `ContainerImage` via `image_uri` / `resolved_image_uri`).
- **AMI `name` (`aws_ec2_ami` only):** admitted only when trimmed value is a
  JSON string of 3–128 printable runes in the AWS CreateImage charset
  (alphanumerics plus `()[] ./-'@_`), passes the free-text hygiene scan, and is
  not the test sentinel `must-not-surface`; never truncated, dropped on failure
  while keeping `ami_id`. Admitted `name` is untrusted creator text and **not
  proven secret-free** (patternless tokens fit the charset). `description` is
  permanently dropped, graph `Name` stays the bare AMI ID, and adjacent drift,
  content-index, bundle, log, and telemetry surfaces never consume `attributes.name`.

## Cloud Resource Graph Paging

`GET /api/v0/cloud/resources` returns a bounded browse page from the
authoritative `CloudResource` graph. Optional equality filters `provider`,
`resource_type`, `region`, `account_id`, `service_kind`, `state`,
`management_origin` (`declared`, `applied`, `observed`), and `owning_repo_id`,
plus case-insensitive substring `q` (minimum 3 characters, backed by `pg_trgm`
GIN), apply before paging. Invalid `management_origin`, `q` under 3 characters,
or incomplete cursor returns `400`. `limit` defaults to `50` (max `200`).
Continue a truncated page with `next_cursor.after_resource_type` and
`next_cursor.after_id`.

The route selects a current, authorized `limit+1` identity page from the
Postgres graph-owner ledger, hydrates only those UIDs from the graph, and
enriches rows with IaC ownership (`management_origin`, `owning_repo_id`,
`terraform_state_address`) plus a closed per-type `attributes` allowlist (EC2,
RDS, S3, ECS, Lambda). Scoped grants apply before `limit`; empty grants return
an empty page without reading either backend, and graph/ledger disagreement
fails closed (`500`). Each row projects `id`, `resource_type`, `name`,
`provider`, `region`, `account_id`, `arn`, `service_name`, `service_kind`,
`state`, `management_origin`, `owning_repo_id`, `terraform_state_address`, and
`attributes` (ordered by `resource_type, id`).

### Cloud Resource Summary

`GET /api/v0/cloud/resources/summary` returns tenant-grant-enforced grouped
counts over the same owner ledger and active facts: `group_by` (`resource_type`
default, `provider`, `service_kind`, `account_id`, `region`,
`management_origin`), the same filters as `/api/v0/cloud/resources`,
`include_catalog` (`true` merges zero-count supported catalog entries when
`group_by` is `resource_type`, `service_kind`, or `provider`; default `false`),
and `limit` (`1..500`, default `100`). Groups order by count descending then key
ascending. With `owning_repo_id`, owner/origin resolution caps at 50 keyset
batches of 500 candidates (25,000 total), setting `truncated: true` if hit.

`GET /api/v0/cloud/resource-types` (MCP `list_cloud_resource_types`) returns
supported cloud resource types merged with observed active counts grouped by
`(provider, service_kind, resource_type)`. Optional filters: `provider`,
`service_kind`, `region`, `account_id`, `management_origin`, `include_catalog`
(default `true`), `limit` (`1..500`, default `100`), keyset cursor
(`after_provider`, `after_service_kind`, `after_resource_type`). Returns
`grouped_by_provider`, `grouped_by_service_kind`, `count`, `limit`, `total`,
`total_types`, `truncated`, `scope`, `include_catalog`, and `pagination`. All
three routes return `501 unsupported_capability` on `local_lightweight`.

### Cloud Resource Relationships

`GET /api/v0/cloud/resources/{id}/relationships` (MCP
`list_cloud_resource_relationships`) traverses bounded 1-hop inbound/outbound
graph edges for one `CloudResource` resolved by canonical `uid`, URL-encoded
`arn`, or bare `resource_id`. Optional parameters: `direction` (`inbound`,
`outbound`, `both` default), `relationship_type`, `target_type`, `account_id`
(disambiguates bare `resource_id`), `limit` (`1..200`, default `50`), opaque
`cursor`. Private CIDRs (`rfc1918`, `link_local`, `private_other`, `unknown`)
and redacted `CidrBlock` UIDs are withheld (`exposure_class` returned instead);
public CIDRs (`public_any`, `public_specific`) are emitted verbatim. Scoped
tokens receive `404` for absent/ungranted anchors (empty grants skip graph
reads) and filter neighbors by `r.scope_id`, `peer.scope_id`, and repository
grants.

## Multi-Cloud DNS Records Readback

`GET /api/v0/cloud/dns-records` (MCP `list_dns_records`) returns keyset-paginated
active DNS records from `dns_records_current` (`aws_dns_record`,
`cloudflare_dns_record`, fingerprinted `gcp_dns_record` and `azure_dns_record`)
with resolved `zone_cloud_resource_uid` and uniquely resolved
`target_cloud_resource_uid`. Optional filters: `provider`, `account_id`,
`hosted_zone_id`, `hosted_zone_name`, `record_name`, `record_type`, `target`,
`owning_repo_id`, `limit` (`1..200`, default `50`), opaque `cursor`. Scoped
tokens intersect granted scopes and `owning_repo_id` (empty grant returns
`truth.basis = "no_backend_read"` without querying Postgres);
`local_lightweight` returns `501 unsupported_capability`.

## Security Group Rules

`GET /api/v0/cloud/security-groups/rules` (MCP `list_security_group_rules`,
capability `security.network.security_groups`) lists structured AWS EC2
security-group ingress/egress rules. Filters: `account_id`, `region`, `vpc_id`,
`security_group_id`, `security_group_name`, `direction` (`ingress`/`egress`),
`protocol`, `port` (matches `from_port..to_port` or all-ports), `peer_kind`
(`cidr`/`security_group`/`prefix_list`), `public_only`/`is_public`,
`exposure_class`/`cidr_scope`, `limit` (default `50`, max `200`), opaque
`cursor`. Private CIDRs are redacted; public CIDRs return raw alongside
`cidr_scope`, `exposure_class`, and `is_public`.

## Live Kubernetes resource routes

These routes read live objects observed by the Kubernetes live collector from
`kubernetes_live_objects_current` (one row per `(cluster_id, object_id)`), and
topology adds a bounded graph neighborhood. All three return `501` without the
capability and `503` without a live object reader (never an empty page).

| Route | MCP tool | Answers |
| --- | --- | --- |
| `GET /api/v0/kubernetes/resources` | `list_kubernetes_resources` | Keyset-paged live objects (`limit` `1..200`, `400` out of range, no clamp; ordered by `cluster_id, namespace, kind, name, object_id`; filter-bound `next_cursor`, `400` on filter mismatch) |
| `GET /api/v0/kubernetes/resources/summary` | `count_kubernetes_resources` | Grouped live counts (`group_by`: `cluster`, `namespace`, `kind`, `environment`, `node_instance_type`; `limit` `1..200` buckets in `value` order; empty `value` = unbound; `total_buckets`, `total_objects`; freshness = newest `observed_at` or `unavailable` if empty) |
| `GET /api/v0/kubernetes/topology/{object_id}` | `get_kubernetes_topology` | Bounded neighborhood for path-escaped `object_id` (`cluster_id` disambiguates multi-cluster collisions, else `409`) |

- **Shared filters (list and summary; each value <=512 bytes):** `cluster_id`,
  `namespace`, `kind`, `q` (case-insensitive name substring, >=3 chars), `label`
  (single `key=value`), `image_ref`, `service_account`, `node_name`,
  `workload_id`, `environment`, and `repo_id`. Because the collector does not
  record owning repositories, `repo_id` runs a two-step read: the graph resolves
  `DEPLOYS_FROM` GitOps applications and `SYNCS_RESOURCE` workloads up to 500
  granted `(cluster_id, object_id)` pairs (emitting `repo_binding` omission if
  capped; ungranted `repo_id` matches only `owning_repo_id` with
  `repo_binding.not_granted`; missing graph reader returns `503`).
- **List row fields:** `object_id`, `cluster_id`, `namespace`, `kind`,
  `api_version`, `name`, `labels`, `desired_replicas`, `ready_replicas`,
  `pod_phase`, `images`, `service_account`, `node_name`, `hostnames`,
  `lb_hostnames`, `owning_repo_id`, `workload_id`, `argocd_app`, `observed_at`.
- **Topology response:** `anchor`, `graph_label`, and six sections (`ownership`,
  `traffic`, `compute`, `storage`, `secret_iam`, `gitops_code`), each capped at
  25 neighbors (`section_limit`) with edge `path`, `evidence_source`, and
  `resolution_method`. Grants apply before `section_limit`; truth names capped
  sections and `<section>.grant_filtered` counts (distinct withheld neighbors
  summed across hops). Kinds with no graph label (e.g. ConfigMap) return anchor,
  empty sections, and a `graph` omission.
- **Attached `live_kubernetes` blocks (<=25 grant-filtered objects):** attached
  on `trace_repo_to_infrastructure` (always present with `status`),
  `get_service_story` (present when bound or read failed), and
  `investigate_resource` / `trace_resource_to_code` (via `BACKED_BY`,
  `EXPOSED_VIA`, `READS_REMOTE_SECRET` to CloudResource/DNSRecord). Failed live
  reads report `read_failed` without failing the parent response.
- **Scoped tokens:** filter rows by granted repositories/scopes (empty grant =
  empty `200` with no backend read; ungranted topology anchor = `404`).
  Topology neighbors enforce per-type ownership (Kubernetes by scope, Repository
  by ID, WorkloadInstance by repo/deployment source, CloudResource only via
  granted WorkloadInstance `USES`, DNSRecord by scope/owning repo/routed cloud
  owner — cloud-collector-only tokens do not see cloud resources here).
