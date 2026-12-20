# Cloud Inventory And Resource Paging

## Cloud Inventory Readback

`GET /api/v0/cloud/inventory` returns reducer-owned canonical
`reducer_cloud_resource_identity` rows (one per `cloud_resource_uid`). It is
filterable by `provider` (aws/gcp/azure/cloudflare), a scope selector, and
`management_origin` (declared/applied/observed). Results are paginated via
`limit` and `cursor` parameters. `local_lightweight` returns
`unsupported_capability`.

The scope selector is one of:

- `scope_id` -- the exact canonical ingestion scope id. A scope is one
  collector partition, not the whole provider account: for AWS specifically,
  the collector claims work per account+region+service, so one AWS account can
  span many scope ids (`go/internal/collector/awscloud/awsruntime/source.go`).
  `scope_id` takes precedence when given alongside an account selector.
- `account_id` (AWS or Cloudflare), `project_id` (GCP), or `subscription_id` (Azure) -- the
  raw provider account/tenant identifier. **Requires the matching `provider`**
  (`account_id` requires `provider=aws` or `provider=cloudflare`, `project_id` requires
  `provider=gcp`, `subscription_id` requires `provider=azure`; any other
  provider value is rejected). Unlike
  `scope_id` this is **not** compared against the scope id itself (#5238:
  earlier revisions did, which silently matched zero rows for any real
  multi-scope account, on every provider); it resolves against the canonical
  payload's normalized `account_id` field, which the reducer writes from the
  admitting source fact's own identity field (AWS/Cloudflare `account_id`, GCP
  `project_id`, Azure `subscription_id` -- see `go/internal/reducer/
  cloud_inventory_admission_writer.go`), and therefore returns every canonical
  row across every scope that shares that identifier. AWS `account_id`, Cloudflare `account_id`, and
  Azure `subscription_id` are required identity fields on every admitting
  source fact, so this always resolves for those two providers. GCP
  `project_id` is genuinely **optional** (`sdk/go/factschema/gcp/v1/
  resource.go`): an organization- or folder-level Cloud Asset Inventory asset
  has no project. The reducer derives it from the asset's `full_resource_name`
  when a `projects/<id>` segment is present (the common, project-scoped case);
  a resource with no such segment has no `account_id` value and is correctly
  absent from every `project_id`-filtered read while remaining visible under
  an unscoped `provider=gcp` read.

**The matching provider is required alongside an account alias -- not just
any provider.** `account_id`, `project_id`, and `subscription_id` all resolve
against the SAME shared canonical `account_id` payload key, with no provider
baked into the predicate itself. AWS account ids and GCP project *numbers*
(as distinct from project IDs) are both plain decimal strings, and the GCP
derivation above can populate `account_id` from a numeric
`full_resource_name` segment -- so a caller who omits `provider`, or supplies
the *wrong* provider for the alias used, risks a genuine cross-provider
collision: one `account_id` value silently matching another provider's
unrelated resource for an all-scopes caller. Requiring a provider narrows the
blast radius but does not by itself prevent the mismatch --
`provider=gcp&account_id=...` would otherwise still be accepted and could
resolve against the GCP resource whose normalized `account_id` happens to
equal the supplied value, even though `account_id` is documented as the
AWS-specific alias. `GET /api/v0/cloud/inventory` and MCP
`list_cloud_resource_inventory` both reject: an account alias supplied
without `provider`; and an account alias supplied with a provider other than
its documented match (`account_id`→`aws`/`cloudflare`, `project_id`→`gcp`,
`subscription_id`→`azure`) -- both as `invalid_argument` (HTTP 400) -- rather
than searching across, or silently resolving against, another provider's
keyspace.

**Rollout window:** `account_id`/`project_id`/`subscription_id` only resolve
against rows admitted by the reducer AFTER this fix deploys. A scope's
currently-active generation -- the one that was live at deploy time -- was
admitted by the OLD reducer code and carries no `account_id` key on its
canonical payload at all, so it will not match any `account_id`/`project_id`/
`subscription_id` filter (though `scope_id` and unfiltered/`provider`-only
reads are unaffected) until that scope's next collector sync activates a new
generation. No forced re-sync is required as a deploy step: the normal
scheduled collector cadence for that scope closes the gap on its own next run.
An operator who needs `account_id` filtering to be authoritative immediately
after deploy should trigger a fresh sync for the scopes they care about rather
than wait for the next scheduled run.

**Distinguishing "no such account" from "not yet re-admitted."** Without more,
a zero-row response to an `account_id`/`project_id`/`subscription_id`-filtered
request is ambiguous between two very different states: the account genuinely
does not exist, or the account's data is still behind the rollout window
above. To resolve this, a zero-result account-alias-filtered call runs one
additional bounded Postgres check (never on the unfiltered/`scope_id` path,
and never when the alias filter already matched rows) for whether any
canonical row in the same provider/access scope predates the rollout. The
result is surfaced as a `warning_flags` array on the response:

- `account_alias_rollout_gap` — a pre-rollout row exists in scope; the zero
  rows do **not** prove the account does not exist, and the answer will become
  authoritative once that scope's next collector sync re-admits it.
- `account_alias_rollout_gap_check_failed` — the disambiguation check itself
  could not run; the primary (empty) result still stands, but the check
  could not confirm or rule out a rollout gap.
- Absent — the check ran and found no pre-rollout row in scope, so the zero
  rows are a genuine no-such-account/no-such-scope result.

`warning_flags` is never present for a `scope_id`-filtered or unfiltered
request, nor for any account-alias-filtered request that already returned at
least one resource, because the disambiguation query only fires for the one
case a caller cannot otherwise resolve from the response alone.

Each resource item in the `resources` array carries:

| Field | Description |
| --- | --- |
| `cloud_resource_uid` | Canonical shared identity key |
| `provider` | Normalized provider token: `aws`, `gcp`, `azure`, or `cloudflare` |
| `resource_type` | Provider resource type string |
| `management_origin` | Strongest contributing evidence layer |
| `scope_id` | Canonical ingestion scope id of the resource's admitting collector partition |
| `generation_id` | Evidence generation that produced this row |
| `source_state` | Provider-neutral truth label derived from `management_origin` |
| `evidence` | Per-layer boolean flags: `declared`, `applied`, `observed` |
| `tag_value_fingerprints` | Optional keyed non-reversible tag value markers; raw tag values are never returned |
| `identity_policy_evidence` | Optional bounded Azure identity-policy rows (keyed fingerprints only; no raw principal GUIDs or assignment scopes) |
| `resource_change_freshness` | Optional sanitized Azure Resource Graph change rows (no raw provider targets or actor ids) |
| `attributes` | Optional bounded provider-specific attributes. See below for what each provider surfaces. |

The `attributes` field is present only when the provider source fact carried
attribute evidence the route is allowed to surface, and its contract differs
by provider:

- **GCP** surfaces its typed-depth payload as a bounded redaction-safe
  passthrough (e.g. `table_type`, `schema_field_count`, `kms_key_name`,
  `clustering_fields` for BigQuery tables; `routing_mode`,
  `auto_create_subnetworks`, `mtu`, `subnetwork_count` for VPC networks).
  Values are redaction-safe scalars and string-arrays.
- **AWS** surfaces a CLOSED allowlist, scoped to the
  strongest deployed-code signals the collector already observes:
  `task_definition_arn`, `image_uri`, `resolved_image_uri`, `code_sha256`,
  `package_type`, `version`, `platform_version` (EKS cluster),
  `release_version` (EKS node group), `addon_version` (EKS add-on),
  `ami_id` (EC2 instance), `runtime` (Lambda function), and a `containers` array (from ECS running tasks)
  reduced per element to `{image, image_digest}`. `package_type` is the bounded
  Lambda packaging discriminator (`Zip`/`Image`). For `aws_ec2_ami` only, the
  route additionally surfaces the AMI `name` (structurally validated creator
  text; see below). The AMI `description` is never surfaced for any resource.
  Every other AWS attribute key
  (for example `cluster_arn`, `role_arn`, `kms_key_arn`, `network_interfaces`,
  `environment`, `vpc_config`, or a container's `name`/`runtime_id`) is
  dropped before the route ever sees it. For `aws_appsync_graphql_api` only,
  the route also surfaces `api_key_count` and `api_key_lifecycles`, an ordered
  list containing only `expires` and `deletes` timestamps. The AWS SDK's
  `ApiKey.Id` is a bearer credential, so IDs and descriptions are discarded
  before they enter newly collected scanner facts. The route also suppresses
  legacy `aws_appsync_api_key` identity rows that may remain in an active
  generation; this read filter does not erase historical fact or graph data.
- **Azure** uses the same closed-allowlist mechanism as AWS, but the
  allowlist is currently empty: the `azure_cloud_resource` fact this route
  reads carries no image or version key today (Azure's runtime image
  evidence is emitted as a separate `azure_image_reference` fact kind not
  yet wired into this admission path), so no Azure resource surfaces an
  `attributes` field yet. Every raw Azure attribute (`arm_resource_id`,
  `subscription_id`, `resource_group`, `tenant_id`, `tags`, the redacted
  `extension` object, ...) is dropped.

`attributes` surfaces deployed-code identity evidence — image references
(`image_uri`, `resolved_image_uri`, the ECS `containers[].image`) and the
owning `task_definition_arn` — which necessarily name the image, registry, and
repository for the caller's own resources. The five patch-level additions are public software version or image identifiers: EKS platform_version, node group release_version, add-on addon_version, EC2 ami_id, and Lambda runtime. None is a credential or secret-bearing object, and each is still admitted only as a scalar by the closed allowlist. This route is account-scoped (it is
filtered by `scope_id`/`account_id`), so those identifiers are the operator's
own, not another tenant's. What is never present is any credential, secret, or
non-image infrastructure locator: `cluster_arn`, `role_arn`, `kms_key_arn`,
`network_interfaces`, `environment`, `vpc_config`, a container's
`name`/`runtime_id`, or the Azure `arm_resource_id`/`subscription_id`/`tags`
bag are all dropped before the route ever sees them.

### Lambda `code_sha256` is display-only, not correlated (bounded gap)

For a **zip-packaged** Lambda function (`attributes.package_type` == `Zip`)
that carries a `code_sha256`, the resource row additionally carries a bounded
`code_sha256_correlation` object that states, explicitly, that the code hash is
**not** correlated to any CI or package hash:

```json
"code_sha256_correlation": {
  "status": "uncorrelated",
  "truth_basis": "display_only_evidence",
  "unsupported_reason": "zip_code_sha256_no_ci_counterpart"
}
```

A Lambda `code_sha256` is `base64(SHA256(the exact deployment .zip))` computed
by AWS over the uploaded package bytes. Eshu collects **no** hash that covers
those bytes, so a byte-equal join cannot exist and no join is attempted:

- The GitHub Actions `artifact_digest` hashes GitHub's **own re-zipped**
  archive (and Eshu consumes it as a container-image digest), not the Lambda
  package.
- Package-registry hashes are of published tarballs/wheels/module zips, not the
  Lambda deployment zip.
- OCI image digests are of container image manifests.

The `code_sha256` is therefore surfaced only as **display-only evidence**; the
limitation is stated programmatically on the row rather than left silent. This
field is **not** present for an **image-packaged** Lambda
(`package_type` == `Image`): its deployment code is the container image, which
*is* correlated to the OCI `ContainerImage` through `image_uri` /
`resolved_image_uri`.

### AMI `name` is admitted creator text, not proven secret-free (bounded admission)

For `resource_type` `aws_ec2_ami` only, the row surfaces `attributes.name`:
the image name serves distro/version identification for CVE triage
(`platform_details` says only Linux/UNIX vs Windows; the name says
`ubuntu-jammy-22.04` or `RHEL-9.3`) and human-readable golden-image identity.
The name is admitted ONLY when every structural condition holds at the loader:
a JSON string (never stringified), 3-128 runes (the AWS CreateImage maximum),
printable with no controls, inside the exact AWS CreateImage charset
(alphanumerics plus `()[] ./-'@_`), and passing the shared free-text hygiene
scan as a drop trigger. Anything else is dropped with `ami_id` and all typed
fields intact. The name is never truncated. Surrounding whitespace is trimmed
before validation: the trimmed value is what is admitted and served, never the
padded original. One exact test string is additionally dropped as a name value
even though it fits the charset: `must-not-surface`, the drop sentinel shared
by the allowlist tests (issue #9450) — exact-sentinel preservation, not secret
detection.

The admitted name is untrusted creator-controlled text and is explicitly NOT
proven secret-free: a patternless bare token fits the charset and will pass.
That limitation is stated here rather than hidden, and it is a condition of
the admission ruling (issue #9525). The AMI `description` is permanently
excluded: unconstrained mutable prose whose marginal signal over `name` is
small, so it is dropped at the loader even from a rogue producer payload.
The graph node `Name` stays the bare AMI id: node materialization reads the
typed top-level `Name` field only, never `attributes.name`.

Adjacent surfaces carry no creator text: the runtime-drift value comparison
keys only EC2-instance, Lambda, and ECS-task-definition resource types, so an
AMI name never enters drift classification; inventory attributes are not
content-indexed; `reportbundle` and `evidredact` never read cloud inventory
attributes; loader diagnostics log only the fact kind and a redacted identity,
never attribute values; admission telemetry labels are provider and outcome
only.

## Cloud Resource Graph Paging

`GET /api/v0/cloud/resources` returns a bounded browse page from the
authoritative `CloudResource` graph. Optional equality filters `provider`,
`resource_type`, `region`, `account_id`, `service_kind`, `state`,
`management_origin` (`declared`, `applied`, or `observed`), and
`owning_repo_id`, plus case-insensitive substring search `q` (minimum 3
characters so queries stay backed by the `pg_trgm` GIN index), are applied
before paging. Invalid `management_origin`, `q` shorter than 3 characters, or
incomplete cursor values return HTTP 400. Continue a truncated page by passing
both `next_cursor.after_resource_type` and `next_cursor.after_id`.

The route first selects a current, authorized `limit+1` identity page from the
Postgres graph-owner ledger, hydrates only the returned `uid` values from the
graph, and enriches rows with IaC ownership metadata (`management_origin`,
`owning_repo_id`, `terraform_state_address`) plus a closed, non-secret per-type
`attributes` allowlist (EC2, RDS, S3, ECS, Lambda) from active Postgres facts
and authorized graph edges. Scoped-token grants are evaluated before the page
limit; an empty grant returns an empty page without reading either backend, and
graph/ledger disagreement fails closed rather than serving partial data.

Each row projects `id`, `resource_type`, `name`, `provider`, `region`,
`account_id`, `arn`, `service_name`, `service_kind`, `state`,
`management_origin`, `owning_repo_id`, `terraform_state_address`, and
`attributes` (omitting empty optional fields). The response remains ordered by
`resource_type`, then `id`, and includes `resources`, `count`, `limit`,
`truncated` (also true if a bounded `management_origin` scan cap or graph
`owning_repo_id` lookup cap is hit), the applied `scope`, and `next_cursor` when
another page exists.

### Cloud Resource Summary

`GET /api/v0/cloud/resources/summary` returns tenant-grant-enforced grouped
counts over the same owner ledger and active facts, accepting `group_by`
(`resource_type` default, `provider`, `service_kind`, `account_id`, `region`, or
`management_origin`), the
same optional filters as `/api/v0/cloud/resources`, and `limit` (1-500, default
100). Responses return `group_by`, `total`, `groups` (`[{key, count}]` ordered
by count descending then key ascending), `count`, `limit`, `truncated`, and
`scope`. With `include_catalog=true` and `group_by` set to `resource_type`,
`service_kind`, or `provider`, supported-type catalog entries with no observed
resources merge into the full group set as zero-count buckets before paging
(default `false`), so the returned buckets describe the merged set while
`total` still counts only observed resources. When `owning_repo_id` is
supplied, the route resolves canonical owner and `management_origin`
precedence across at most `50` keyset batches of `500` candidate rows
(`25,000` candidate rows total); reaching that scan cap before exhausting
candidates sets `truncated: true` alongside the counted groups.

`GET /api/v0/cloud/resource-types` returns the supported cloud resource-type
catalog merged with observed active counts, grouped by the
`(provider, service_kind, resource_type)` triple. Optional filters are
`provider`, `service_kind`, `region`, `account_id`, and `management_origin`.
`include_catalog` defaults to `true`: catalog types with no observed resources
appear as zero-count rows, merged over the full observed set before keyset
paging (`limit` 1-500, default 100; continue with `next_cursor` values
`after_provider`, `after_service_kind`, and `after_resource_type`). Each row
projects `provider`, `service_kind`, `resource_type`, `count`, and
`supported`. Responses also return `grouped_by_provider` and
`grouped_by_service_kind` rollups over the full merged set, plus `count`,
`limit`, `total`, `total_types`, `truncated`, `scope`, `include_catalog`, and
`pagination`. The MCP companion tool is `list_cloud_resource_types`. All three
routes return `unsupported_capability` on `local_lightweight`.

### Cloud Resource Relationships

`GET /api/v0/cloud/resources/{id}/relationships` traverses bounded 1-hop inbound
and outbound graph relationships anchored on one `CloudResource` resolved by
canonical `uid`, `arn` (URL-encode path slashes in `{id}`), or bare
`resource_id`. Optional query parameters: `direction` (`inbound`, `outbound`,
or `both`, default `both`), `relationship_type` (case-insensitive verb filter),
`target_type` (case-insensitive neighbor `resource_type` or graph label filter),
`account_id` (disambiguates bare `resource_id` lookups), `limit` (`1..200`,
default `50`), and opaque keyset `cursor` (`next_cursor` from a truncated page).

Each edge returns `direction`, `relationship_type`, `source` and `target`
identities (`uid`, `name`, `resource_type`, `account_id`, `region`, `arn`,
`label`), and allowlisted non-secret edge and neighbor attributes. Private CIDRs
(`rfc1918`, `link_local`, `private_other`, `unknown`) and redacted `CidrBlock`
UIDs are never emitted; callers receive `exposure_class` instead, while public
CIDRs (`public_any`, `public_specific`) are emitted verbatim. Scoped tokens
receive HTTP 404 when the target resource is absent or outside caller grants
(empty grants short-circuit with zero graph queries), and neighbor edges/nodes
are filtered by `r.scope_id`, `peer.scope_id`, and repository grants. The MCP
companion tool is `list_cloud_resource_relationships`.

## Multi-Cloud DNS Records Readback

`GET /api/v0/cloud/dns-records` returns a bounded, keyset-paginated readback
of active-generation DNS records materialized into `dns_records_current` by
`DomainDNSRecordMaterialization` (`aws_dns_record` raw records,
`cloudflare_dns_record` raw or redacted records, plus fingerprinted
`gcp_dns_record` and `azure_dns_record` records) with resolved
`zone_cloud_resource_uid` and exact uniquely resolved `target_cloud_resource_uid`.

Optional filters: `provider` (`aws`, `gcp`, `azure`, `cloudflare`), `account_id`,
`hosted_zone_id`, `hosted_zone_name`, `record_name`, `record_type`, `target`,
`owning_repo_id`, `limit` (`1..200`, default `50`), and opaque keyset `cursor`
(`next_cursor` from a prior truncated page).

Scoped tokens intersect rows with granted ingestion scopes and owning
repositories (`owning_repo_id`); an empty grant returns an empty page with
`truth.basis = "no_backend_read"` without querying Postgres. `local_lightweight`
returns `unsupported_capability`. The MCP companion tool is `list_dns_records`.

## Security Group Rules

`GET /api/v0/cloud/security-groups/rules` lists structured AWS EC2
security-group ingress and egress rules (capability
`security.network.security_groups`). It supports `account_id`, `region`,
`vpc_id`, `security_group_id`, `security_group_name`, `direction`
(`ingress`/`egress`), `protocol`, `port` (matched against the rule
`from_port..to_port` range or all-ports rules), `peer_kind`
(`cidr`/`security_group`/`prefix_list`), `public_only`/`is_public`, and
`exposure_class`/`cidr_scope` filters with deterministic bounded pagination
(`limit` default 50, max 200; opaque keyset `cursor`). Private CIDRs are redacted;
only public CIDRs are returned raw alongside `cidr_scope`, `exposure_class`,
and `is_public`. The matching MCP tool is `list_security_group_rules`.
