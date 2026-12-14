# internal/reducer/documentation/graphmodel

Builds the documentation graph projection for #12263. The Neo4j writer
lives in `internal/storage/cypher/edge/writer/document`.

## What It Builds

| Output | Source facts | Rule |
| --- | --- | --- |
| `DocumentationDocument` node | `documentation_document` | The winning fence per document id decides. A tombstone deletes the node. |
| `(:AlertRule)-[:DOCUMENTED_IN]->(:DocumentationDocument)` | node `source_url` | Exact `runbook_url` match. Only one document may carry the URL. |
| `(:DocumentationDocument)-[:REFERENCES_WORK_ITEM]->(:WorkItem)` | `documentation_link` (`work_item`) | Exact `work_item_key` match stored on `referenced_work_item_keys`; two-sided convergence with `edge/writer/workitem`. |
| `DOCUMENTS_REPO` rows | `documentation_link` | A `repository` link inside a section only (preserves multi-segment GitLab subgroups). |

`BuildWrite` sweeps a complete generation's missing documents. A delta
generation deletes only the documents it changed that have no live fact.
Sweeps and deletions carry the generation's winning fence over every fact
it loaded. A late replay of an older generation therefore never removes a
newer node.

`LinkEdgeRows` keys each row on the section uid and the normalized remote
URL. `repositoryidentity.NormalizeRemoteURL` produces that URL, so a
mixed-case or `.git` link matches. The storage template keeps a
`repository_id` basis that a mention already wrote, so a URL match never
downgrades it.

## Not Routed

- External URIs, Jira search links without an exact issue key, owner-only
  repository URLs, and repository links outside a section write nothing.

## Telemetry

`Projector` records `eshu_dp_graph_bridge_writes_total{family="documentation_document_graph"}`
by outcome. It sets the span attributes
`documentation_document_graph.fence_rejected` and
`documentation_document_graph.undecodable_skipped`. It also logs
`documentation document graph projection completed`. That log is raised to
WARN when a stored fence rejected a write.
