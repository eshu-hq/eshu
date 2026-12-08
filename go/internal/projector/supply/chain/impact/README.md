# Supply-chain-impact projector intents

## Purpose

This package recognizes vulnerability, security-alert, package-identity,
SBOM, and OCI evidence in one scope generation and builds the reducer intent
that asks the reducer to recompute `supply_chain_impact`: the
vulnerability-to-package-to-deployment join that tells an operator which
running workloads are affected by a CVE, an EPSS score change, a known-
exploited flag, a suppression decision, a newly observed package/image/host
identity, or a declared runtime version. Sixteen fact kinds trigger it because
any one of them can be the side of the join that arrives last: a CVE can land before the package that
carries it is known, a parseable `sbom.document`-only generation removes
prior SBOM components (#11689), a package identity or OCI manifest can
land after the vulnerability intelligence that already names it, and runtime
declarations or AWS SSM host application/platform facts trigger full EOL and
CPE evaluation. Unparseable
`sbom.document` envelopes (`parse_status` in `unparseable`, `parse_failed`,
`malformed`, `invalid`) are skipped. Clean SBOM-removal generations on SBOM
scopes (`sbom://`, `sbom_attestation:`, or `sbom-attestation:`) — completely empty or carrying
only clean attestation facts with no `sbom.warning`,
`scanner_worker.warning`, or unparseable document/statement — also raise a
retracting pass so removed SBOM documents retract prior findings and reopen
foreign holders, while warning-bearing or malformed scans do not. Non-derived
`scanner_worker` scopes (`image:`, `scanner-worker:`, `scanner_worker:`,
strictly excluding `image://derived/`) also trigger `supply_chain_impact` on
`vulnerability.os_package` or clean `scanner_worker.analysis` facts while
refusing to retract on `scanner_worker.warning` (#11943 Stage 2B-1).

A git generation that changes a manifest or lockfile holds none of those
sixteen kinds, so before #9874 a new or removed pin changed nothing until an
advisory scope reran. Now every git generation (one holding a git repository
fact, delta or full) that has none of the sixteen kinds enqueues one marker
intent with payload `trigger: manifest_dependency`, anchored on its earliest
dependency row (a `content_entity` Variable with `config_kind` dependency,
source `git`, not a central version declaration, tombstones included) or, when
it holds none, on its repository fact (#9874 ruling F2: a deleted lockfile or a
zero-row re-index changes findings with no dependency row to show for it). The
entity key stays `supply_chain_impact:<scope>`, so a push that changes 500 pins
is one intent; a generation that changed no dependency costs one marker pass
that reopens nothing.
The marker is exclusive: a generation that also holds one of the sixteen kinds
keeps the ordinary intent and no marker. The reducer branch for the marker is
in `go/internal/reducer/supplychain/core/manifest_trigger.go`.

## Ownership boundary

The package owns only the trigger selection, the reason string, and the
reducer-intent value. The root `internal/projector` package validates
scope-generation boundaries, constructs and owns the immutable fact lookup,
preserves family order, and owns projection lifecycle, queue writes,
retries, and telemetry. The reducer's `DomainSupplyChainImpact` handler
(`go/internal/reducer/supplychain/core/impact.go`) owns the cross-source join
that resolves affected packages, deployment/environment evidence read
through `crossscope.dependencyCatalog`'s `ci_cd_run_correlation` link, and
the durable finding write; none of that happens here.

## Exported surface

- `BuildSupplyChainImpactReducerIntent` builds the `supply_chain_impact`
  intent, anchored to the earliest accepted fact across the sixteen candidate
  kinds in original generation order (`FirstAcrossKinds`, not the earliest
  fact of the first-checked kind).

See `doc.go` for the full godoc contract.

## Dependencies

The builder depends on `internal/projector/intent.FactLookup`,
`internal/projector/intent.ReducerIntent`, and
`internal/projector/intent.SourceSystem`; this package must not import the
root projector package — root already imports this package to dispatch to
it, so the reverse import would cycle. It reads `internal/facts` (and
`internal/facts/cloud`) for the sixteen fact-kind constants and
`internal/reducer` for the domain constant. There is no decode seam. Fifteen
candidate kinds read only envelope fields;
`sbom.document` and clean SBOM-removal checks inspect `parse_status`, and
the manifest marker predicate (`manifest_trigger.go`) reads a few payload keys
from the already-decoded map, most selective first, and decodes no JSON. Its
worst case (a generation of non-dependency Variables) is measured by
`BenchmarkManifestDependencyTriggerNoDependency`; see
(#9874).

## Telemetry

This package emits no signal directly. Root intent enqueue remains covered by `eshu_dp_reducer_intents_enqueued_total`; the reducer handler retains `eshu_dp_reducer_executions_total`, `eshu_dp_reducer_run_duration_seconds`, and `eshu_dp_supply_chain_impact_findings_total` for its cross-source join. The #9874 marker intent is counted by the same enqueue metric; its reducer outcome is counted under `cause=manifest_dependency` on `eshu_dp_supply_chain_impact_fanout_total`.

## Gotchas / invariants

- The trigger fires on the earliest fact across all sixteen candidate kinds
  in original generation order, via `FirstAcrossKinds` — not "earliest fact
  of the first-checked kind." A vulnerability fact earlier in
  `candidateFactKinds` does not outrank an SBOM or package-identity fact
  that arrived first in the actual generation.
- `SourceSystem` is the shared two-tier `projectorintent.SourceSystem`: a
  trimmed `SourceRef.SourceSystem`, falling back to a trimmed
  `CollectorKind`. The pre-extraction root helper
  (`supplyChainImpactSourceSystem`) had the identical two-tier body — this
  package's own tests pin both tiers with the two set to DIFFERENT values,
  so a regression that swapped the tiers would fail the test rather than
  pass on a same-value fixture.
- The `Reason` string varies by trigger fact kind (security alert, package
  identity, SBOM component, SBOM document, suppression, OCI subject, or the
  generic vulnerability fallback) and the `supply_chain_impact:<scope>` entity key is
  fixed; both are pinned by this package's own tests. Unlike the
  `cicd/run/correlation` family, the root fan-out parity fixture
  (`../../../scope_generation_intents_fanout_parity_test.go`) DOES cover this
  domain: it carries a `package-registry.package` fact ahead of a
  `security_alert.repository_alert` fact and asserts `factID:
  "package-identity-1"`, `entityKey:
  "supply_chain_impact:mixed:fanout:demo"`, `reason: "package registry
  identity observed"`, `sourceSystem: "package_registry"` in
  `fanOutParityExpectations[reducer.DomainSupplyChainImpact]`, and this
  domain's position in `fanOutParityExpectedOrder` (immediately after
  `DomainSecretsIAMTrustChain`, immediately before
  `DomainSecurityAlertReconciliation`) — do not assume the parity fixture is
  a safe net for a family without checking it first; here it genuinely is
  one.
- The payload is never decoded here and no schema version is checked here;
  the reducer handler owns that, plus the cross-source join over
  vulnerability, package, SBOM, and OCI evidence, and the deployment/
  environment evidence read through `crossscope.dependencyCatalog`.
- The root dispatcher tests that go through `buildProjection` stay at root in
  `../../../supply_chain_impact_projection_test.go`.

## Verification

Run the package contract tests, the root dispatcher tests, the ordered
fan-out parity and probe-count tests, the projector package tree,
package-doc and path mirrors, dirgate, telemetry coverage, and the
golden-corpus gates selected by the changed paths.

## Related docs

- [Projector architecture](../../../README.md)
- [Intent contract](../../../intent/README.md)
