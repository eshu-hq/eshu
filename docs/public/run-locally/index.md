# Run locally

Use these docs when you want Eshu running on your laptop. **Docker Compose with
Neo4j** (via [eshu-deploy](https://github.com/eshu-hq/eshu-deploy)) is the
supported local setup for both evaluation and local development right now.

If this is your first time with Eshu, use
[First Successful Run](../getting-started/first-successful-run.md) before
choosing a deeper local mode. It closes the loop from startup to one indexed
repository and one useful answer.

| Path | Status | Start here when | Runtime shape |
| --- | --- | --- | --- |
| [Docker Compose](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md) | Supported | You are evaluating Eshu, developing Eshu locally, or need the HTTP API and MCP services running together. | Containers for Neo4j, Postgres, schema migration, bootstrap indexing, API, MCP server, ingester, reducer, and projector. Use `compose/docker-compose.yaml` for published pre-built images or `compose/docker-compose.neo4j.yml` to build from a local `eshu` checkout. |
| [Local binaries](local-binaries.md) | Unvalidated (embedded NornicDB) | You are installing host helper binaries (`eshu index`, `eshu admin`) or explicitly validating NornicDB for future embedded local work. | The local `eshu` owner process starts embedded Postgres, embedded NornicDB, `eshu-ingester`, and `eshu-reducer`. Embedded NornicDB is not currently validated; use Docker Compose for local development instead. |

## Quick choice

- Use [Docker Compose (`compose/docker-compose.yaml`)](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md)
  to run the full local stack with Neo4j and published pre-built images (no
  `eshu` checkout or Go build needed).
- Use [Docker Compose (`compose/docker-compose.neo4j.yml`)](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md)
  pointed at your `eshu` checkout when you are developing Eshu and want your
  local source changes built into the containers.
- Use [Local MCP](mcp-local.md) to connect an assistant or editor client to the
  Compose MCP service (`http://localhost:8081/mcp` on the default stack).
- Avoid embedded local binary mode (`eshu graph start` / workspace-local
  `eshu mcp start`) for routine development until NornicDB (or another embedded
  graph backend) is validated.

## Important setup difference

The default Docker Compose stack (`compose/docker-compose.yaml`) pulls
published images and requires only an `eshu-deploy` checkout. The source-build
Compose stack (`compose/docker-compose.neo4j.yml`) builds Eshu containers from
a local `eshu` checkout. Host binary installs use
`./scripts/install-local-binaries.sh` because `go install .../cmd/eshu@latest`
installs only the `eshu` binary, not the Eshu-prefixed helper binaries on
`PATH`.

## Next Steps

- [Run Docker Compose](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md)
- [Connect MCP locally](mcp-local.md)
- [Index repositories](../use/index-repositories.md)
- [Local binaries (unvalidated embedded mode)](local-binaries.md)
