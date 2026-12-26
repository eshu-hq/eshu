<!-- docs-catalog
title: Index repositories
description: Explains the local and Compose paths for indexing source, infrastructure, and docs repositories.
type: how-to
audience: practitioner
entrypoint: true
landing: false
-->

# Index repositories

Indexing turns source code, infrastructure files, docs, and deployment config
into Eshu facts, content, and graph relationships. This page lists the ways to
start indexing. For a guided first pass through the Compose path, follow the
[Index Repositories tutorial](../tutorials/index-repositories.md).

## Before you begin

Run the Docker Compose commands from an
[eshu-deploy](https://github.com/eshu-hq/eshu-deploy) checkout with Docker
Compose installed. Keep the repositories you want to index under the directory
you set as `ESHU_FILESYSTEM_HOST_ROOT`.

The host CLI and local-service paths also require the Eshu binaries on `PATH`
(run the installer from your [eshu](https://github.com/eshu-hq/eshu) checkout):

```bash
./scripts/install-local-binaries.sh
export PATH="$(go env GOPATH)/bin:$PATH"
```

## Choose an indexing path

| Path | Use it when |
| --- | --- |
| Docker Compose bootstrap | You want the supported local stack (Neo4j + Postgres) to index a mounted directory on startup. |
| Host CLI into Compose stores | Compose is already running and you want to index another checkout from your terminal. |
| Local Eshu service (unvalidated) | You are explicitly testing the unvalidated embedded NornicDB owner (`eshu graph start`). Use Docker Compose for routine local development instead. |

## Bootstrap with Docker Compose

```bash
export ESHU_FILESYSTEM_HOST_ROOT="$HOME/src"
export ESHU_REPOSITORY_RULES_JSON='{"exact":["payments-api","payments-infra"]}'

docker compose -f compose/docker-compose.yaml up
```

Use this when you want API, MCP, ingester, reducer, projector, Postgres, and
Neo4j running together using published pre-built images. To build from a local
`eshu` checkout while developing Eshu, configure your `eshu` checkout path per
the [eshu-deploy Compose guide](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md)
and run `docker compose -f compose/docker-compose.neo4j.yml up --build`.

## Host CLI into Compose stores

Start Compose from your `eshu-deploy` checkout:

```bash
docker compose -f compose/docker-compose.yaml up -d
```

Point the host CLI at the Compose stores (Neo4j is the supported canonical
backend for both local Compose and deployments):

```bash
export ESHU_GRAPH_BACKEND=neo4j
export NEO4J_URI=bolt://localhost:7687
export NEO4J_USERNAME=neo4j
export NEO4J_PASSWORD=change-me
export DEFAULT_DATABASE=neo4j
export ESHU_NEO4J_DATABASE=neo4j
export ESHU_POSTGRES_DSN=postgresql://eshu:change-me@localhost:15432/eshu
export ESHU_CONTENT_STORE_DSN=postgresql://eshu:change-me@localhost:15432/eshu
```

Use `scan` when you want the readiness wait:

```bash
eshu scan .
```

Use `index` when you only need to launch `eshu-bootstrap-index`:

```bash
eshu index .
```

If you are explicitly testing a NornicDB backend instead of Neo4j (not
currently validated for local development or deployment), set
`ESHU_GRAPH_BACKEND=nornicdb`, `DEFAULT_DATABASE=nornic`, and
`ESHU_NEO4J_DATABASE=nornic`.

## Start a local Eshu service (unvalidated)

Embedded local service mode (`eshu graph start` with embedded NornicDB) is not
currently validated; use Docker Compose with Neo4j above for local development.
If you are explicitly testing or qualifying embedded mode:

```bash
eshu graph start --workspace-root "$PWD"
```

See [Run locally](../run-locally/index.md#local-binaries-unvalidated).

## Verify the indexed repositories

For the workspace-local owner, generate the Codex MCP configuration:

```bash
eshu mcp setup --platform codex
```

Copy the printed `[mcp_servers.eshu]` block into `~/.codex/config.toml`. Then
open the target repository as the Codex workspace, restart Codex, and ask it
to call `get_index_status` with `{}`. When the status is `healthy`, call
`list_indexed_repositories` with `{"limit": 25, "offset": 0}` and confirm that
the bounded page contains the repository.

For Local Compose or another API-backed runtime, use the CLI:

```bash
eshu index-status
eshu list
eshu stats
```

Compose defaults to API `http://localhost:8080`.

## Exclude local noise

`.eshuignore` is the repo-local ignore file for Eshu indexing when a path is
valid repository content that should not enter discovery, parsing, fact
emission, or graph projection. Use `.eshu/discovery.json` instead when an ignore
decision needs an operator reason, a preserve override, or skip metrics labeled
`user:<reason>` (`.eshu/vendor-roots.json` remains accepted for compatibility).

### Default skips

The Git collector already prunes common cache, dependency, virtualenv, build,
coverage, and package-manager directories (`.git`, `.terraform`,
`.terragrunt-cache`, `node_modules`, `vendor`, `dist`, `build`, `target`,
`coverage`, `Pods`, `__pycache__`, `site-packages`, plus AWS SAM, CDK, and
Serverless local caches) and generated or binary-like suffixes (`.log`, `.out`,
`.min.js`, `.min.css`, `.map`, `.pyc`, `.class`, `.dll`, `.so`, `.exe`, `.o`,
`.a`, `.wasm`). Before adding a broad ignore, verify whether the path is already
pruned; broad names like `vendor/`, `bin/`, `charts/`, and lockfiles can be real
source inputs in some repositories. Add `.eshuignore` or `.eshu/discovery.json`
entries for other tool-local IaC trees such as `.pulumi/`, `.crossplane/`, or
`.terramate-cache/` only when they are valid repo content but not useful graph
input.

### Syntax and `.gitignore` interaction

Place `.eshuignore` at the repository root or inside a subtree. Eshu uses the
same matcher for `.gitignore` and `.eshuignore`: blank lines and `#` comments
are ignored, `!` negates a previous match, leading `/` anchors to the file's
directory, trailing `/` marks a directory-only rule, and literal segments plus
`*`, `?`, and `[]` globs are supported. Files are evaluated from the repo root
down to the file's parent directory, with later matches overriding earlier ones.

- Only `.gitignore` files inside the target repository apply; parent workspace
  `.gitignore` files do not leak into sibling repositories.
- Nested `.gitignore` and `.eshuignore` files apply only within their subtree.
- Ignore-only file changes do not force filesystem repo re-selection unless the
  ignore rules themselves change.
- Use `.gitignore` for normal generated files ignored by Git; use `.eshuignore`
  for Eshu-specific indexing choices.

### Examples

Plain `.eshuignore`:

```text
# Local state and generated outputs that are valid repo files but not useful graph input.
*.tfstate
*.tfstate.*
*.tfvars
*tfplan*
generated/
fixtures/large-vendor-copy/
public/assets/*.map

# Keep a hand-written fixture inside a broader generated directory.
!generated/fixture-source/
```

Reasoned `.eshu/discovery.json`:

```json
{
  "ignored_path_globs": [
    {"path": "_old/**", "reason": "archived-site-copy"},
    {"path": "public/js/fotorama.js", "reason": "static-browser-library"}
  ],
  "preserved_path_globs": [
    {"path": "_old/custom-authored/**"}
  ]
}
```

### Verification and references

```bash
cd go
go test ./internal/collector/repo/discovery \
  -run 'TestResolveRepositoryFileSetsHonorsRepoLocalEshuIgnoreScopingAndNestedNegation|TestResolveRepositoryFileSetsHonorsRepoLocalGitignoreScopingAndNestedNegation' \
  -count=1
go test ./internal/collector \
  -run 'TestNativeRepositorySelectorSelectRepositoriesFilesystemIgnoresEshuignoredManifestChurn|TestNativeRepositorySelectorSelectRepositoriesFilesystemIgnoresGitignoredManifestChurn|TestNativeRepositorySelectorSelectRepositoriesFilesystemReselectsWhenIgnoreRulesChange' \
  -count=1
```

See also [CLI Reference](../reference/cli-reference.md#indexing-and-watch),
[Environment Variables and Configuration](../reference/environment-variables.md#configuration-surfaces),
and [Local testing discovery advisory](https://github.com/eshu-hq/eshu/blob/main/docs/internal/testing/discovery-advisory.md).
