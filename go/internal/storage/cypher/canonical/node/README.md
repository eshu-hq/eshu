# Canonical node support data

This package owns the canonical node-write support data the graph writer
dispatches: the node-phase Cypher templates (`templates.go`), the
entity-label sets the retract phase scans by source domain
(`retract_labels.go`, including the `RetractEntityLabels` union), the
entity-metadata normalization helpers (`metadata.go`), and the canonical
code-target existence checker (`check.go`).

Under it also owns the statement-free parts for the canonical
edge-domain families: the structural families (`argocd_edges.go`,
`atlantis_edges.go`, `gitlab_edges.go`, `helm_chart_edges.go`,
`helm_template_value_edges.go`, `kustomize_edges.go`,
`kustomize_resource_edges.go`),
the code/projection families (`code_call_edges.go` with its registry,
`code_call_retract.go`, `instantiates_edges.go`, `rationale_edges.go`,
`documentation_edges.go`, `handles_route_edges.go`, `runs_in_edges.go`,
`invokes_cloud_action_edges.go`, `codeowners_edges.go`,
`submodule_edges.go`, `deployable_unit_edges.go`), and the
repository-relationship templates (`relationships_edges.go`). Each family
resolves to leaf-local `Part` values (`parts.go`); the parent `cypher`
package wraps them into executable statements in the family's thin root
seam, preserving operation, parameters, family order, and Drain flags.

`documentation_edges.go` is a multi-type family since: it owns the
`DOCUMENTS` and `DOCUMENTS_REPO` edge types, returned by
`DocumentationMaterializedEdgeTypes()`. Its templates cover code entity,
workload, and `CloudResource` targets (`DOCUMENTS`), and `Repository` targets
(`DOCUMENTS_REPO`), matched either by canonical repository id or by
`Repository.normalized_remote_url`. A repository id match keeps its
`match_basis` over a URL match for the same section and repository. The three
documentation retracts delete both edge types. `RepositoryUpsertCypher` in
`templates.go` sets `normalized_remote_url`.

The graph writer itself stays in the parent `cypher` package
(`CanonicalNodeWriter.Write` and its phase builders). The parent qualifies
every symbol it uses (`node.RetractFilesCypher`, `node.EntityMetadataProperties`,
`node.RetractCodeEntityLabels`, `node.NewChecker`, `node.AtlantisEdgeParts`).

The moved templates keep their original Cypher bytes and parameters.
Changes to their MATCH, MERGE, or SET clauses affect graph truth and must
follow the Cypher performance and materialization proof requirements in the
root agent guidance.
