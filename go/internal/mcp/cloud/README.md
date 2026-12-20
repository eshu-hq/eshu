# MCP cloud registrations

## Purpose

This package owns the MCP tool definitions for provider-neutral cloud
inventory, cloud resource list/summary, and runtime-drift reads. It keeps
their names, descriptions, and input schemas in a leaf package below the MCP
root.

## Ownership boundary

This package owns registration data only. `internal/mcp` still owns global tool
order, route resolution, HTTP dispatch, authorization, response envelopes, and
telemetry. Query validation and storage reads remain in `internal/query` and its
storage dependencies.

## Exported surface

- `InventoryTools` returns the cloud resource inventory definition.
- `RuntimeDriftTools` returns the multi-cloud runtime-drift definition.
- `ResourceTools` returns the `list_cloud_resources`, `count_cloud_resources`,
  `list_cloud_resource_types`, and `list_cloud_resource_relationships`
  definitions backed by `/api/v0/cloud/resources` (keyset-paged),
  `/api/v0/cloud/resources/summary` (`limit`/`offset` bucket pagination),
  `/api/v0/cloud/resource-types` (keyset-paged catalog merge), and
  `/api/v0/cloud/resources/{id}/relationships` (keyset-paged 1-hop traversal).
- `SSMHostInventoryTools` returns the `list_ssm_host_inventory` and
  `count_ssm_host_inventory` (`limit`/`offset` group pagination) definitions.
- `DNSRecordTools` returns the multi-cloud DNS record readback definition (`list_dns_records`).

See `doc.go` for the godoc contract.

## Dependencies

- `internal/mcp/contract/tool` owns the dependency-neutral `ToolDefinition`
  shape used by both constructors.

## Telemetry

None. Registration only constructs in-memory data. MCP transport and dispatch
telemetry remain in `internal/mcp`, while the HTTP handlers retain the shared
API request duration and error metrics.

## Gotchas / invariants

- The import path ends in `cloud`, while the declared package is `cloudtools`.
  The root uses an explicit alias so registration ownership is clear at the
  assembly call sites.
- Keep `InventoryTools`, `RuntimeDriftTools`, `SSMHostInventoryTools`,
  `ResourceTools`, and `DNSRecordTools` separate. The parent registry appends
  newly added constructors at the end of `ReadOnlyTools()` to preserve existing
  tool positions.
- Constructors return fresh definitions. Keep both names, descriptions, input
  schemas, and their local order byte-for-byte compatible unless an MCP
  contract change is approved.
- Provider-specific aliases remain explicit: `account_id` requires AWS or
  Cloudflare, `project_id` requires GCP, and `subscription_id` requires Azure.
  Registration must not expose raw provider locators or credentials.

## Related docs

- [MCP package](../README.md)
- [MCP tool contract](../contract/tool/README.md)
- [Multi-cloud collector contract](../../../../docs/public/reference/multi-cloud-collector-contract.md)

## Verification

From `go/`, run `go test ./internal/mcp/... -count=1` and
`go vet ./internal/mcp/...`. From the repository root, run
`scripts/verify-package-docs.sh`.
