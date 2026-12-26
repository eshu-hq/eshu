# Runtime and Storage Legacy Variables

Legacy Go environment variables read by runtime, storage, and component-provenance paths pending registration in `go/internal/envregistry/`. See [Environment Variables](environment-variables.md) and [Environment Registry](env-registry.md) for the primary configuration surface.

| Variable | Default | Service | Notes |
| --- | --- | --- | --- |
| `ESHU_WATCH_PATH` | local service sets it | local child processes | Workspace path handed to local child processes. Do not set manually. |
| `ESHU_COMPONENT_PROVENANCE_CERTIFICATE_IDENTITY` | unset | API, MCP, workflow coordinator, component extension collector | Expected Sigstore certificate identity when `ESHU_COMPONENT_TRUST_MODE=strict`. |
| `ESHU_COMPONENT_PROVENANCE_OIDC_ISSUER` | unset | API, MCP, workflow coordinator, component extension collector | Expected Sigstore OIDC issuer when `ESHU_COMPONENT_TRUST_MODE=strict`. |
| `ESHU_COMPONENT_PROVENANCE_PREDICATE_TYPE` | `slsaprovenance1` | API, MCP, workflow coordinator, component extension collector | Supported Cosign attestation predicate type for strict component trust. |
| `ESHU_COMPONENT_COSIGN_BINARY` | `cosign` | API, MCP, workflow coordinator, component extension collector | Optional Cosign binary override for strict component trust. Do not pass registry tokens through Eshu env; use Cosign's own registry auth mechanisms. |
| `ESHU_CONTENT_ENTITY_BATCH_SIZE` | `300` | bootstrap-index, ingester/projector, projector | Rows per `content_entities` upsert statement. Values must be `1..4000`. |
| `ESHU_CONTENT_WRITER_BATCH_CONCURRENCY` | runtime default | Postgres content writer | Concurrent Postgres content-write batches. Keep within database connection headroom. |
| `ESHU_LOCAL_AUTHORITATIVE_DEFER_CONTENT_SEARCH_INDEXES` | unset / `false` | `eshu graph start` local service | Defers expensive content trigram search indexes during local-authoritative bulk load, then restores them after drain. |
| `ESHU_NEO4J_PROFILE_GROUP_STATEMENTS` | `false` | ingester, bootstrap-index | Logs grouped-write statement attempt timing for Neo4j investigations. |
