# Scoped-Token MCP Catalog Sweep

The catalog-sweep harness moved out of this repository with the frontend and
Auth/MCP E2E extraction. It now lives in
[eshu-e2e](https://github.com/eshu-hq/eshu-e2e), alongside the rest of the
MCP-identity end-to-end suites, and runs against the
`docker-compose.e2e.yaml` stack in
[eshu-deploy](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md#mcp-identity-auth-e2e-stack).

Issue #5167 asks that every MCP tool succeeds with a personal token whose role
covers it, and that a route which cannot be tenant-filtered refuses a scoped
token and says why. The sweep proves both on a fresh stack: the route policy
is derived from the MCP source (in `eshu-hq/eshu-mcp`), every registered tool
is called with a scoped personal token, ledger and shared-key-only routes
must answer the route-policy `403` with a disclosed reason, and a negative
control proves the same token cannot read an ungranted repository.

Run instructions, the per-tool argument and expected-class tables, and the
evidence format are maintained in `eshu-e2e`. Nothing in this repository runs
the sweep anymore.
