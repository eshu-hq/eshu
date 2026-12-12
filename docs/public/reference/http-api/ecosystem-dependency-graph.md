# Ecosystem Dependency Graph

`GET /api/v0/ecosystem/dependency-graph` returns the whole ecosystem
dependency graph in one bounded, read-only call. The `scope` query parameter
selects the repository set: `connected` (the default) returns indexed
repositories with at least one verified cross-repo edge, `platform` returns
repositories with platform, GitOps, IaC, or Crossplane evidence, and `all`
returns every indexed repository visible to the caller. The platform scope is
derived from entity labels and platform edges, never from repository names.
An optional comma-separated `match` glob list narrows the result by repository
name or slug. Each repository carries its canonical `id` and its outgoing
typed edges (including Crossplane `SATISFIED_BY`) and a sorted dependency
list. Each outgoing edge carries the canonical `target_id` of its target
repository next to the display `target` name, so clients can join edges to
repositories by id even when two repositories share a name. Unless
`include_summaries=false`, each repository also carries `file_count`,
`entity_count`, sorted `languages`, and the top ten `entity_types` from one
batch summary read. Repositories sort by name, then id, and `truncated` is
`true` when a bounded cap cut the graph. Scoped tokens see only repositories
and edges inside their grant, and an empty grant returns an empty graph. The
truth envelope uses capability `platform_impact.context_overview`.
