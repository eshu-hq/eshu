<!-- docs-catalog
title: Contract Reference
description: Groups durable source contracts for facts, collectors, reducers, query surfaces, and generated references.
type: reference
audience: maintainer, practitioner
entrypoint: true
landing: false
-->

# Contract Reference

Contract reference pages define durable Eshu interfaces and source-of-truth
rules. Use them when changing or auditing behavior that crosses service,
collector, reducer, query, API, MCP, or generated-reference boundaries.

## Start Here

| Need | Reference |
| --- | --- |
| Fact shape, versioning, and reducer guarantees | [Fact Envelope Reference](fact-envelope-reference.md) and [Fact Schema Versioning](fact-schema-versioning.md) |
| API and MCP contracts | [HTTP API](http-api.md), [MCP Reference](mcp-reference.md), and [MCP Tool Contract Matrix](mcp-tool-contract-matrix.md) |
| Environment source of truth | [Environment Variables and Configuration](environment-variables.md) and [Environment Variable Registry](env-registry.md) |
| Documentation IA metadata | [Docs Catalog Metadata](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/docs-catalog.md) |
| Collector contracts | [Collector Repository Migration Policy](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/collector-extraction-policy.md), [Multi-Cloud Runtime Collector Contract](multi-cloud-collector-contract.md), and provider-specific collector contracts |
| Evidence and answer contracts | [First-Run Evidence, Bundles, and Citation Handles](first-run-evidence.md) and [Answer Packet Contract](answer-packets.md) |

## Placement

This area is for exact lookup, not first-run reading. Tutorials and how-to
guides should link here for details instead of copying contract language into
human onboarding pages.

## Generated Reference Ownership

`docs/public/reference/env-registry.md` and the family pages under
`docs/public/reference/env-registry/` are generated from
`go/internal/envregistry`. Regenerate them with `bash
scripts/generate-env-registry-doc.sh`; verify drift with `bash
scripts/verify-env-registry-doc.sh`. Do not edit the generated pages by hand.

## HTTP API Versioning and Migration

!!! note "Implementation status"
    - `/api/v1/` alias: implemented (resolves to the same handlers and payloads as `/api/v0/`).
    - `Deprecation` / `Sunset` headers and `ESHU_API_V0_SUNSET_DATE`: planned for V-2.

Eshu's HTTP API uses version prefixes to provide a predictable upgrade window:

- **`/api/v0/`** — the original API surface, supported until the sunset date carried in response headers once V-2 lands.
- **`/api/v1/`** — the alias for the current live surface, serving identical handlers, request/response bodies, and status codes with no deprecation headers.

### Deprecation Headers (RFC 8594)

Once V-2 lands, every `/api/v0/` response carries [RFC 8594](https://datatracker.ietf.org/doc/html/rfc8594) headers while `/api/v1/` carries neither:

| Header | Value | Meaning |
| --- | --- | --- |
| `Deprecation` | `true` | The endpoint is deprecated; clients should migrate to `/api/v1/`. |
| `Sunset` | `<HTTP-date>` | Date (12 months after V-2 introduction, configurable via `ESHU_API_V0_SUNSET_DATE`) after which `/api/v0/` may be removed. |

### Migration and Rollback

1. Replace `/api/v0/` with `/api/v1/` in clients, scripts, CI pipelines, and OpenAPI codegen (regenerate from `GET /api/v1/openapi.json`, which declares both versions).
2. Keep bearer tokens, auth flows, `Accept: application/eshu.envelope+json`, and error-code handling unchanged.
3. Remove `Deprecation` / `Sunset` header handling after switching.
4. To roll back during migration while both prefixes are active, revert the URL prefix to `/api/v0/` (never ship a rolled-back client past the sunset date).
