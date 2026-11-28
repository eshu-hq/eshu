# Story Missing Evidence Alignment

This note records the no-regression evidence for issues #1420 and #1423.
The change keeps vulnerability and repository story answers aligned with
evidence Eshu has already emitted, without adding new collection, graph write,
queue, or runtime behavior.

## Scope

- `reducer_supply_chain_impact_finding.missing_evidence` now distinguishes
  absent runtime evidence from runtime evidence that exists but is not linked
  all the way to a vulnerable package.
- Supply-chain impact explanation maps those precise missing reasons back to
  the service and environment hops.
- Repository story no longer reports `deployment_surface_unknown` when a
  repository already has workload evidence plus delivery or deployment
  evidence, even when platform labels are absent.

The input shape is in-memory reducer and query fixtures: one advisory/package
consumption path with workload identity and no service catalog correlation,
one deployment-and-workload path with no service catalog correlation, one
supply-chain explanation row with precise missing reasons, and one repository
story row with one workload plus a controller delivery artifact. The terminal
row counts are one impact finding or one story response per focused fixture.
No graph backend, Bolt session, Postgres queue row, scanner worker, hosted
collector claim, or external provider call is involved.

## Issue #1668 Operational Anchors

Supply-chain impact findings may attach reducer-proven service and environment
anchors after package impact is established, but only through explicit
operational evidence. Repository-scoped CI/CD environment rows attach to a
finding when the finding already has a reducer-owned workload, service, or
deployment anchor for the same repository. Repository-only package findings do
not inherit environments from repository names, image tags, branches, or
free-text paths, and provenance-only deployment rows remain missing evidence.

No-Whole-Graph-Traversal Evidence: no Cypher or graph read path changed. The
reducer only reorders and filters facts already loaded by the bounded
`ListActiveSupplyChainImpactFacts` repository follow-up allowlist, and the query
tests read the same persisted row fields that the API and MCP routes already
return.
