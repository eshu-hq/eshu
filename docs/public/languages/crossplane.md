# Crossplane Parser

This page tracks the checked-in Go parser contract in the current repository state.
Canonical implementation: `go/internal/parser/registry.go` plus the entrypoint and tests listed below.

## Parser Contract
- Language: `crossplane`
- Family: `iac`
- Parser: `DefaultEngine (yaml)`
- Entrypoint: `go/internal/parser/yaml_language.go`
- Fixture repo: `tests/fixtures/ecosystems/crossplane_comprehensive/`
- Unit test suite: `go/internal/parser/yaml/engine_yaml_semantics_test.go`
- Integration validation: compose-backed fixture verification (see [Local Testing Runbook](../reference/local-testing.md))

## Capability Checklist
| Capability | ID | Status | Extracted Bucket/Key | Required Fields | Graph Surface | Unit Coverage | Integration Coverage | Rationale |
|-----------|----|--------|------------------------|-----------------|---------------|---------------|----------------------|-----------|
| Composite Resource Definitions (XRDs) | `composite-resource-definitions-xrds` | supported | `crossplane_xrds` | `name, line_number` | `node:CrossplaneXRD` | `go/internal/parser/yaml/engine_yaml_semantics_crossplane_test.go::TestDefaultEngineParsePathYAMLCrossplaneResources` | Compose-backed fixture verification | - |
| XRD group, kind, version | `xrd-group-kind-version` | supported | `properties` | `name, line_number, kind, group, claim_kind` | `property:XRD.properties` | `go/internal/parser/yaml/engine_yaml_semantics_crossplane_test.go::TestDefaultEngineParsePathYAMLCrossplaneResources` | Compose-backed fixture verification | - |
| Compositions | `compositions` | supported | `crossplane_compositions` | `name, line_number` | `node:CrossplaneComposition` | `go/internal/parser/yaml/engine_yaml_semantics_crossplane_test.go::TestDefaultEngineParsePathYAMLCrossplaneResources` | Compose-backed fixture verification | - |
| Composition composite type ref | `composition-composite-type-ref` | supported | `crossplane_compositions` | `name, line_number, composite_api_version, composite_kind` | `property:Composition.composite_ref` | `go/internal/parser/yaml/engine_yaml_semantics_crossplane_test.go::TestDefaultEngineParsePathYAMLCrossplaneResources` | Compose-backed fixture verification | - |
| Composition resources list | `composition-resources-list` | supported | `crossplane_compositions` | `name, line_number, resource_count, resource_names` | `property:Composition.resources` | `go/internal/parser/yaml/engine_yaml_semantics_crossplane_test.go::TestDefaultEngineParsePathYAMLCrossplaneResources` | Compose-backed fixture verification | - |
| Claims | `claims` | supported | `k8s_resources` | `name, line_number, api_version, kind` | `node:K8sResource` + `edge:SATISFIED_BY -> CrossplaneXRD` | `go/internal/parser/yaml/engine_yaml_semantics_crossplane_test.go::TestDefaultEngineParsePathYAMLCrossplaneResources`, `go/internal/reducer/crossplane/satisfied_by_edge_rows_test.go`, `go/internal/reducer/crossplane/satisfied_by_composite_kind_test.go` | Compose-backed fixture verification | A Claim or direct Composite Resource (XR) is never parser-labeled (issues #5347, #12641): it parses as a generic K8sResource row and the reducer correlation layer classifies it by resolving (group, kind) against exactly one CrossplaneXRD's (spec.group, spec.claimNames.kind) for a Claim or (spec.group, spec.names.kind) for a direct XR, materializing the SATISFIED_BY edge. |
| Package install source repository | `crossplane-package-install-deploys-from` | supported | n/a (ingestion-time evidence, not a parser bucket) | `crossplane_package, crossplane_package_kind, crossplane_object_name, crossplane_match_mode, crossplane_package_identity, matched_value` | `edge:Repository-[DEPLOYS_FROM]->Repository` (`CROSSPLANE_PACKAGE_INSTALL`) | `go/internal/relationships/crossplane_package_evidence_test.go`, `go/internal/relationships/crossplane_b7_fixture_test.go`, `go/internal/relationships/catalog_anchor_superset_test.go` | B-7 golden corpus (`crossplane-platform-packages` -> `crossplane-config-base`: `rc-179`, `rn-crossplane-package-install-evidence-artifact`, HTTP/MCP `get_repo_context` + `POST /api/v0/relationships/edges`, issue #12665) | Discovered in Go at ingestion-commit time (`discoverCrossplanePackageEvidence`, issue #12641) from a `pkg.crossplane.io` Configuration, Provider, or Function `spec.package`; the reducer later admits the evidence. An owner-qualified path matches only a repository whose owner/name `repo_slug` (or remote URL) equals the path's last two segments; a single-segment or ECR path matches only an exact repository name. Exactly one other repository emits the edge; zero, 2+, or same-repo matches emit nothing and are tallied by `eshu_dp_crossplane_package_resolution_total`. |
| Package dependency source repository | `crossplane-package-dependency-depends-on` | supported | n/a (ingestion-time evidence, not a parser bucket) | `crossplane_package, crossplane_package_kind, crossplane_object_name, crossplane_match_mode, crossplane_package_identity, matched_value` | `edge:Repository-[DEPENDS_ON]->Repository` (`CROSSPLANE_PACKAGE_DEPENDENCY`) | `go/internal/relationships/crossplane_package_evidence_test.go`, `go/internal/relationships/crossplane_b7_fixture_test.go`, `go/internal/relationships/catalog_anchor_superset_test.go` | B-7 golden corpus (`crossplane-platform-packages` -> `crossplane-config-network`: `rc-180`, `rn-crossplane-package-dependency-evidence-artifact`, HTTP/MCP `get_repo_context`, issue #12665) | Same fail-closed resolution as package installs, applied to each `meta.pkg.crossplane.io` package's `spec.dependsOn` entry (`configuration`, `provider`, `function`, or `package` with `kind`). |

## Framework And Library Support

Supported today:

- Crossplane is infrastructure evidence, not application-framework reachability.
- XRDs, Compositions, composition resource lists, and Claims are modeled as
  Crossplane configuration evidence.
- Crossplane package installs and package `dependsOn` entries link the
  repository holding the manifest to the repository that builds the package,
  when the package path names exactly one indexed repository.

Not claimed today:

- Composition patch transforms, Composition Function pipeline behavior, managed
  resource runtime state, and provider-specific semantics are not modeled.

## Known Limitations
- Composition patch transforms are not modeled as graph edges
- XRD validation schema details are not extracted
- Package references to upstream community packages (for example
  `xpkg.upbound.io/crossplane-contrib/...`) stay unresolved unless that exact
  owner/name repository is indexed. A same-named fork under another owner is
  never matched, and an ECR or single-segment package name shared by two
  indexed repositories is treated as ambiguous.
- Usage of Composition Functions (pipeline steps) is not captured as structured nodes
- A Composition's `compositeTypeRef` is stored as properties only; no
  `CrossplaneComposition -> CrossplaneXRD` edge is materialized. Issue #12641
  leaves it out of scope because it needs its own edge type, writer, and
  coverage registration.
- A Claim is edge-only (issue #5347): it stays a `K8sResource` node — the
  `SATISFIED_BY` edge to its `CrossplaneXRD` IS the classification, never a
  `CrossplaneClaim` graph label. Relabeling would collide with the per-label
  generation-retract in the canonical node writer and risk deleting live
  `K8sResource` nodes, so no node ever carries the `CrossplaneClaim` label.
  `cypher.CrossplaneSatisfiedByEdgeWriter` MERGEs the edge when a
  `K8sResource` row's (group, kind) — derived from its `api_version`/`kind`,
  not a parse-time label — resolves against exactly one `CrossplaneXRD`'s
  (`spec.group`, `spec.claimNames.kind`) for a Claim (`resolution_mode`
  `group_claim_kind`) or (`spec.group`, `spec.names.kind`) for a direct
  Composite Resource (`group_composite_kind`, issue #12641). A
  cluster-scoped-only XRD with no `claimNames` is joinable by its composite
  kind alone. A zero-match row is an ordinary Kubernetes object, and a 2+
  match across either identity (including one XRD's claim kind equal to
  another's composite kind) is ambiguous; both produce no edge
  (see [Edge Source-Tool Provenance](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/edge-source-tool-provenance.md)).
  `POST /api/v0/impact/blast-radius` with `target_type: crossplane_xrd`
  reports `complete: true` with `SATISFIED_BY` listed as `materialized: true`
  in `coverage` (see
  [HTTP API reference](../reference/http-api/iac-content-infra.md)).
- Cross-scope XRD-lag false-negative window (closed, issue #5476): the
  SATISFIED_BY correlation is intentionally ungated within a repo (the Claim
  and any same-repo XRD are projector-canonical nodes committed before the
  correlation intent is enqueued, so no same-scope race exists), but a Claim
  resolving against an XRD from a *different* repo depends on that platform
  repo's XRD already being active by the time the Claim's own generation runs
  its correlation. If the XRD's repo is ingested for the first time *after*
  the Claim repo's latest generation, the Claim's own materialization pass
  finds zero XRD facts — a false negative (the edge is real but not yet
  observable), not a wrong answer. This no longer requires the Claim repo to
  produce a new generation to close: when a scope's generation carrying an
  active `CrossplaneXRD` activates,
  `postgres.CrossplaneSatisfiedByRedriveSweeper` durably discovers every OTHER
  scope with an active, unresolved `K8sResource` Claim or direct XR matching
  that XRD's `(group, claimNames.kind)` or `(group, names.kind)` and
  re-enqueues (or reopens) that scope's
  SATISFIED_BY materialization intent — without re-ingesting the Claim repo.
  The sweep is bounded (only scopes with a matching Claim, keyset-paginated,
  index-backed — see `fact_records_active_k8s_claim_redrive_idx`) and durably
  resumable (`crossplane_satisfied_by_redrive_state` records completion per
  XRD source-generation, so a crash mid-sweep retries safely and a completed
  generation is never re-swept); `cmd/projector`'s
  `runCrossplaneRedriveCatchUpLoop` periodically reclaims a sweep left
  incomplete by a transient error or a crashed process, since the live
  post-activation trigger alone cannot recover one. See
  `go/internal/storage/postgres/crossplane/sweep.go` for
  the implementation and `go/internal/storage/postgres/crossplane/README.md`
  for the fencing and trigger design. This does not contradict the blast-radius
  `coverage` fields: `materialized:true`/`complete` report that a writer
  produces the SATISFIED_BY edge type (the writer-existence contract from
  #5330), not that every possible edge instance is currently present — the
  same eventual-consistency property every cross-repo correlation edge (e.g.
  RUNS_IMAGE, which still carries this same unclosed gap) has, since no
  correlation edge can form until both endpoints are ingested.
