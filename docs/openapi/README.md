# OpenAPI

This directory holds checked-in OpenAPI contracts that are not generated from
the public query router.

`runtime-admin-v1.yaml` describes the service-local `/admin/*`, `/healthz`,
`/readyz`, and `/metrics` surface used by long-running runtimes. The canonical
public `/api/v0` OpenAPI document is owned and served at `/api/v0/openapi.json`
by the standalone `eshu-api` repository (with `/api/v0/docs` and `/api/v0/redoc`);
this repository keeps a checked-in snapshot under
`go/internal/runtime/apicontract/openapispec` for offline CLI and capability-inventory
checks.
