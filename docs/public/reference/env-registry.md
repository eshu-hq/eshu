# Environment Variable Reference

<!-- Generated from go/internal/envregistry. Do not edit by hand; regenerate with `bash scripts/generate-env-registry-doc.sh`. -->

This reference is generated from the code-owned registry in `go/internal/envregistry`. It covers the core platform subsystems and the hosted collectors. It is split into one page per subsystem family so each page stays under the repository's Markdown line cap. Run `eshu config validate` to check the current environment against it.

Subsystem anchors such as `#api` and `#auth` moved to the family pages when this reference was split, so a link to `env-registry.md#api` lands at the top of this index. The Subsystems table below links every subsystem section on its family page.

## Pages

| Page | Covers | Variables |
| --- | --- | --- |
<<<<<<< HEAD
| [API, auth, and MCP](env-registry/api-and-auth.md) | Listen addresses, authentication, browser sessions, OIDC and GitHub login, and the MCP server. | 73 |
=======
| [API, auth, and MCP](env-registry/api-and-auth.md) | Listen addresses, authentication, browser sessions, OIDC and GitHub login, and the MCP server. | 71 |
>>>>>>> 30f349ab31 (feat(auth): reconcile declarative identity providers at startup)
| [Runtime and storage](env-registry/runtime-and-storage.md) | Shared runtime settings, Postgres, the graph backend, and backend conformance test knobs. | 70 |
| [Reducer and projection](env-registry/reducer-and-projection.md) | The reducer, projector, workflow coordinator, push hooks, merge checks, and semantic providers. | 180 |
| [Ingester and collector framework](env-registry/collectors-platform.md) | The ingester's git collector, the component package manager, and the component-extension collector. | 49 |
| [Observability, delivery, and security collectors](env-registry/collectors-signals.md) | CI/CD run, security alert, and vulnerability collectors. Jira now collects from its extracted satellite (eshu-hq/eshu-collector-jira). Tempo now collects from its extracted satellite (eshu-hq/eshu-collector-tempo). Loki now collects from its extracted satellite (eshu-hq/eshu-collector-loki). Vulnerability intelligence now collects from its extracted satellite (eshu-hq/eshu-collector-vulnerability-intelligence). SBOM attestation now collects from its extracted satellite (eshu-hq/eshu-collector-sbom-attestation). PagerDuty now collects from its extracted satellite (eshu-hq/eshu-collector-pagerduty). Security alert now collects from its extracted satellite (eshu-hq/eshu-collector-security-alerts). Grafana now collects from its extracted satellite (eshu-hq/eshu-collector-grafana). Prometheus/Mimir now collects from its extracted satellite (eshu-hq/eshu-collector-prometheus-mimir). | 28 |

## Subsystems

| Subsystem | Variables | Page |
| --- | --- | --- |
| [`api`](env-registry/api-and-auth.md#api) | 56 | API, auth, and MCP |
<<<<<<< HEAD
| [`auth`](env-registry/api-and-auth.md#auth) | 10 | API, auth, and MCP |
=======
| [`auth`](env-registry/api-and-auth.md#auth) | 8 | API, auth, and MCP |
>>>>>>> 30f349ab31 (feat(auth): reconcile declarative identity providers at startup)
| [`backend-conformance`](env-registry/runtime-and-storage.md#backend-conformance) | 14 | Runtime and storage |
| [`collector`](env-registry/collectors-platform.md#collector) | 29 | Ingester and collector framework |
| [`collector-cicd-run`](env-registry/collectors-signals.md#collector-cicd-run) | 5 | Observability, delivery, and security collectors |
| [`collector-component-extension`](env-registry/collectors-platform.md#collector-component-extension) | 13 | Ingester and collector framework |
| [`collector-document-import`](env-registry/collectors-signals.md#collector-document-import) | 12 | Observability, delivery, and security collectors |
| [`collector-media-import`](env-registry/collectors-signals.md#collector-media-import) | 11 | Observability, delivery, and security collectors |
| [`component`](env-registry/collectors-platform.md#component) | 7 | Ingester and collector framework |
| [`coordinator`](env-registry/reducer-and-projection.md#coordinator) | 25 | Reducer and projection |
| [`graph`](env-registry/runtime-and-storage.md#graph) | 18 | Runtime and storage |
| [`mcp`](env-registry/api-and-auth.md#mcp) | 7 | API, auth, and MCP |
| [`postgres`](env-registry/runtime-and-storage.md#postgres) | 25 | Runtime and storage |
| [`projector`](env-registry/reducer-and-projection.md#projector) | 3 | Reducer and projection |
| [`push-hooks`](env-registry/reducer-and-projection.md#push-hooks) | 5 | Reducer and projection |
| [`reducer`](env-registry/reducer-and-projection.md#reducer) | 141 | Reducer and projection |
| [`runtime`](env-registry/runtime-and-storage.md#runtime) | 13 | Runtime and storage |
| [`semantic`](env-registry/reducer-and-projection.md#semantic) | 6 | Reducer and projection |
