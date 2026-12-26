# Ecosystem Dependency Graph

`GET /api/v0/ecosystem/dependency-graph` returns the ecosystem dependency
graph as bounded, read-only keyset pages. This REST route is served on the
API ingress, not on the MCP `/mcp/message` host, so page responses are not
constrained by the MCP transport's 64 KiB response cap.

The `scope` query parameter selects the repository set: `connected` (the
default) returns indexed repositories with at least one verified cross-repo
edge, `platform` returns platform-provider repositories, and `all` returns
every indexed repository visible to the caller. The platform scope is
data-driven and never uses repository names: a repository qualifies when it
contains a platform-definition entity (`CrossplaneXRD`,
`CrossplaneComposition`, `ArgoCDApplication`, `ArgoCDApplicationSet`,
`TerraformResource`, `TerraformModule`, `TerraformDataSource`,
`TerragruntConfig`, or `HelmChart`), when it provisions a dependency for
another repository or discovers GitOps configuration in one as a control
plane (ArgoCD or Flux), or when other repositories discover shared workflow
configuration in it (GitHub Actions) or consume it as a shared module,
config, workflow, or IaC source. A consumer application repository that
only holds deployment overlays (`K8sResource`, `KustomizeOverlay`,
`HelmValues`), calls shared workflows outbound, is deployed by an ArgoCD
hub, or is the target of a Helm values holder's image reference does not
qualify; Helm chart providers qualify through the `HelmChart` entity
instead. An optional comma-separated `match` glob list narrows the result
by repository name or slug.

Four optional filters narrow the result. Every invalid value answers 400
before any graph read.

- `include_stubs` (default `false`) controls unindexed repository stubs. By
  default a repository must have a name and be either stamped by the
  canonical projector or contain at least one file, so relationship
  placeholders and empty-name rows are left out of `repositories`,
  `total_count`, and every cursor page. `include_stubs=true` returns them for
  diagnostics. The filter applies to the repository set only; an edge can
  still name a stub as its target, because edges are evidence.
- `org` keeps repositories owned by one organization. The value is trimmed and
  lowercased, is at most 200 characters, and must not contain `/`, `\`, or
  `:`. A repository matches when its `repo_slug` starts with `org/`, or, when
  its slug has no owner, when its remote URL carries the org as a whole path
  segment in HTTPS (`/org/`) or SSH (`:org/`) form. `acme` therefore never
  matches `acme-labs/...` or `other/acme`. When the result has no single
  derivable owner, the response `org` echoes the requested value.
- `verbs` is a comma-separated, case-insensitive list of edge verbs to keep:
  `DEPENDS_ON`, `USES_MODULE`, `DEPLOYS_FROM`, `DISCOVERS_CONFIG_IN`,
  `PROVISIONS_DEPENDENCY_FOR`, `READS_CONFIG_FROM`, and `SATISFIED_BY`. A
  statement the list rules out is not run.
- `exclude_tools` is a comma-separated, case-insensitive list of edge
  `source_tool` values to drop, such as `helm,kustomize`. Values come from the
  [edge source tool vocabulary](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/edge-source-tool-provenance.md). A
  `SATISFIED_BY` edge with no stamped tool counts as `crossplane`.

`verbs` and `exclude_tools` narrow `edges` and `dependencies` only. They do
not change which repositories the scope selects, so a `connected`-scope
repository can appear with no edges when its only edges are filtered out.
`org` and `include_stubs` apply to the page, `total_count`, and the `match`
scan together, after the caller's repository grant.

Repositories sort by name, then id. `limit` sets the page size (default
200, maximum 500; other values answer 400). Each response carries
`total_repos` (repositories in this page), `total_count` (repositories
matching the scope, caller grant, and `match` filters across all pages),
`has_more`, and — while `has_more` is true — an opaque `next_cursor` to pass
back as `cursor` for the next page. A malformed cursor answers 400.
`truncated` is true when `has_more` is true or a bounded scan or edge cap
cut the graph. To tell those apart, `edges_truncated` is present and true
only when an edge statement crossed its cap, so the page's edge set is
incomplete; an ordinary `has_more` page omits it. With `match`, the scan
that feeds name filtering reads at most 5,000 repositories; a larger scope
sets `truncated` and `total_count` then counts only the scanned set.

Each repository carries its canonical `id`, `name`, `repo_slug`, and a
sorted `dependencies` list of outgoing target names. By default it also
carries its outgoing typed `edges` (including Crossplane `SATISFIED_BY`),
each with the canonical `target_id` next to the display `target` name, so
clients can join edges to repositories by id even when two repositories
share a name. With `include_edges=false` the `edges` field is omitted
entirely for a compact projection, while `dependencies` stays. Unless
`include_summaries=false`, each repository also carries `file_count`,
`entity_count`, sorted `languages`, and the top ten `entity_types` from one
batch summary read. Scoped tokens see only repositories and edges inside
their grant — in `total_count` as well as in the page — and an empty grant
returns an empty graph. The truth envelope uses capability
`platform_impact.context_overview`.
