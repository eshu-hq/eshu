# go/coreserve v0.7.0 (tagged)

Moved out of [README.md](README.md) to keep that file under 500 lines.

## v0.7.0

v0.7.0 adds 4 names (129 in the v0.6.2 tag, 133 here), all from the
code-flow read surface, and changes no earlier name or signature. The
parent pin moves to `40ea787acb5d`
(`v0.0.0-20261202141215-40ea787acb5d`), which carries the code-flow
pdg-summary / reaching-def / taint-path mount seams
(eshu-hq/eshu-api#384, #385, #386; core #11972) that this surface
aliases, the hardcoded-secrets and investigation mount seams behind
later code families (core #11975, #11973), the function EXECUTE
grant kind with content probe shapes (core #11979, #11981), and the
fact_records index drops with the retention row-count cache
(core #11984).

- Probe follows the pin: the new pin embeds 427 migration ledger rows
  (416 at the v0.6.2 pin, plus adds-only 391-399 and 402-403 with no
  modifications). A database behind `40ea787acb5d` probes incompatible
  for every operation, so a host that moves to this tag needs core's
  database at or past that commit first. The module closure is 1087
  packages at `40ea787acb5d` (1086 at the v0.6.2 pin; the forwarders
  add none). A consumer that keeps a closure golden regenerates it.
- `code.go` adds `CodeFlowDeps` plus `MountCodeFlowPdgSummary`,
  `MountCodeFlowReachingDef`, and `MountCodeFlowTaintPath`, each only
  its own POST /api/v0/code/flow/* route. All three read through the
  cfg-summary admission (`NewCodeFlowReader`, `CodeFlowReadGrants`):
  the read is kind-parameterized over the same tables and columns, so
  one pool and role serve the family and the manifest does not widen.
  Nil-mux, nil-reader 503, backend-failure 500, and observability
  behavior match the cfg-summary mount exactly.
