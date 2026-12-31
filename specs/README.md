# Specs

`specs/` holds machine-readable contracts consumed by tests, CI gates, and
documentation. Human-edited contracts live at the root; supporting artifacts
are separated into three subdirectories:

| Directory | Role |
| --- | --- |
| `specs/` (root) | Human-edited contract manifests (`*.v1.yaml`, `*.v1.json`) plus select retained generated registries/inventories (`fact-kind-registry.v1.yaml`, `telemetry-registry.v1.json`, `remote-validation-inventory.generated.json`, `docs-truth-surface.v1.json`), `capability-matrix/`, `formal/`, and `agents-invariant-audit/` |
| `specs/baselines/` | Burn-down baselines, skip-lists, shard weights, and docs-set/lockstep manifests (`*.txt`, `*.tsv`) |
| `specs/ci/` | CI gate fragments (`gates.d/`), PR workflow plans (`pr-workflows.d/`), live-test ledger shards (`live-tests.d/`), and CI image digests (`images.v1.json`) |
| `specs/generated/` | Machine-generated contract shards (`fact-kind-registry-contracts.d/`), readiness calibration/weights, and replay coverage reports (see `specs/generated/README.md`) |

## Root Contracts and Retained Registries

- `capability-matrix.v1.yaml` plus `capability-matrix/*.yaml` define
  user-facing capability behavior by runtime profile.
- `capability-catalog.v1.yaml` is the editorial overlay for the capability
  catalog: display names, owner packages, maturity overrides, known gaps, linked
  issues, docs, and the exemption/non-MCP-surface lists. It is reconciled with
  the matrix and the live MCP registry by `go/tools/cmd/capability-inventory` into
  `go/internal/conformance/catalog/data/catalog.generated.json`. See
  `docs/public/reference/capability-catalog.md`.
- `evidence-continuity.v1.yaml` maps the roster of GA and gated
  evidence-centric public capabilities to source fact, projection/read-model,
  API, MCP, empty-state, and negative evidence-loss proof. It is enforced by
  `scripts/verify/evidence-continuity.sh`.
- `language-feature-parity-ledger.v1.yaml` maps public language/config parser
  feature claims to implementation files, test files, docs, parser-backing
  class, deterministic no-provider posture, read surfaces, and gap-tracking
  issues. Each row also declares `ecosystem` (a package ecosystem, or `none`
  with `ecosystem_reason`), `manifest_files`, and `pin_files`. It is enforced by
  `cd go/tools && go run ./internal/devcmd/ci-gates parser-relationship-kit --repo-root ../..`; the manifest and pin files are
  checked against the parser registry by `TestEcosystemManifestAndPinGate*` in
  `go/internal/parser`.
- `fact-kind-registry.v1.yaml` maps every first-party fact kind to its schema
  version, lifecycle owner, reducer domain, projection hook, admission hook,
  read surface, truth profile, and no-provider posture. It is generated from
  the typed fact-family contract declarations in Go source (issue #6629),
  together with the `specs/generated/fact-kind-registry-contracts.d/`
  family/kind/binding shards and catalog pages (producer, disposition, evidence,
  and reducer-binding metadata), `go/internal/facts/fact_kind_registry.generated.go`,
  and `go/internal/facts/FACT_KIND_REGISTRIES.md`. Do not edit any of these by
  hand; regenerate with `scripts/generate/fact-kind-registry.sh`. Enforced by
  `scripts/verify/fact-kind-registry.sh`.
- `replay-depth-requirements.v1.yaml` declares the replay depth-requirement
  taxonomy (C-13, #4366): the retractable graph node types (kept byte-equal to
  `cypher.RetractableNodeEntityLabels()` by a lockstep test), the static
  retractable graph edge types (kept byte-equal to
  `cypher.RetractableEdgeTypes()`), and the reducer drain. The replay-coverage
  gate uses it — plus the fact-kind registry projections and the implemented
  collectors — to require a depth `scenario_type` per applicable surface
  (delta/fault/ordering/crash/cost) and list the missing pairs. Consumed by
  `go/tools/internal/replaycoverage` and
  `scripts/verify/replay-coverage-gate.sh`.
- `authorization-catalog.v1.yaml` defines the v1 built-in roles, explicit
  action grants, data classes, permission families, bootstrap-owner posture, and
  custom-policy deferral that enrich every generated capability catalog entry.
  See `docs/public/reference/capability-catalog.md`.
- `product-claims.v1.yaml` is the public claim-to-proof ledger for broad README
  and docs prose that a single capability marker cannot prove. It binds source
  `product-claim` markers and whole-line quotes to capabilities, owner paths,
  generated surfaces, deterministic proof, catalog proof signals, semantic
  posture, generated surface counts, and issue state. `.github/workflows/contracts.yml`
  checks it as part of the full `go/tools/cmd/capability-inventory -mode docs` scan
  and through the narrower `-mode product-claims` live issue-state check (#4073).
- `backend-conformance.v1.yaml` defines graph-backend capability classes for
  official adapters.
- `scale-lab-corpus.v1.yaml` defines the representative scale-lab corpus,
  privacy, metric, and threshold contract that gates reducer, graph-write,
  API/MCP, and correlation fanout scale work. See
  `docs/internal/testing/representative-corpus-suite.md`.
- `scale-benchmark-artifact.v1.yaml` defines the public-safe benchmark result
  artifact required for large-corpus ingestion, reducer drain, graph-write,
  API, MCP, retry/dead-letter, memory, backend, and before/after proof. See
  `docs/internal/testing/scale-benchmark-artifact.md`.
- `capability-budget-proof.v1.yaml` defines the public-safe per-capability
  proof artifact that binds capability-matrix `p95_latency_ms` and
  `max_scope_size` rows to measured API/MCP budget evidence. It is enforced by
  `scripts/verify/capability-budget-proof.sh`.
- `demo-first-answers.v1.yaml` pins the five zero-credential demo-mode
  questions (epic #4592, issue #4741) to bounded, already-shipped read
  surfaces (a query playbook, an MCP tool, a CLI verb, or an HTTP route) and
  to the golden-corpus-gate cassette families and fixture repos each answer
  depends on. It is the acceptance oracle every sibling demo-mode issue tests
  against. Loaded and referentially validated by `go/tools/internal/demospec`.
- `ifa-coverage-manifest.v1.yaml` maps every derived Ifá surface (each
  fact-kind-registry entry, plus each B-12 evidence-narrowed required
  correlation) to the cataloged Odù that proves it (epic #4389, issue #4394).
  It reuses the replay-coverage manifest's YAML grammar and
  `go/tools/internal/replaycoverage` machinery unchanged; only the `odu` scenario
  kind and `go/tools/internal/ifa`'s own resolver are new. Reconciled by
  `go/tools/internal/ifa.RunCoverage` and `go/tools/cmd/ifa`.
- `ifa-family-registry.v1.yaml` is the single declarative registry of all 44
  materialized-edge families exercised by the Ifá determinism and
  fault-injection gates (#6147, consolidated from the former 88 shell row/pin
  files in #13648). Consumed directly by `scripts/lib/ifa/family-registry.sh`,
  `go/internal/reducer/ifa_family_registry_*_test.go`, and
  `go/tools/internal/ifa` (`LoadFamilyRegistry`).
- `review-lanes.v1.yaml` is the one data source for the receipt-less review
  lanes of the pre-push hook (#12130): tier S size caps and file classes, the
  gate, hook and agent-rule path exclusions (including `.github/` and the
  review-hook source), test-disabling skip patterns, and the row 4a and
  conflict-fix caps. The hook reads it from the anchor commit's tree
  (`go/tools/internal/review/attestation/lanes`, `LoadSpecAt`), and the
  eshu-agent-kit lane text points at it, so the two cannot drift. Validated by
  `ParseSpec` and `TestRealLaneSpecParsesWithTheRulingCaps`.
- `telemetry-registry.v1.json` is the machine-readable inventory of statically
  registered `eshu_dp_*` and `eshu_runtime_*` metric names extracted from
  non-test Go source across `go/`, `sdk/`, and `examples/` (schema version
  `v1`). Regenerate with
  `cd go/tools && go run ./internal/devcmd/ci-gates telemetry-registry --repo-root ../.. --write`;
  drift-checked by `telemetry-registry --check` and the `telemetry-coverage`
  gate.
- `agents-invariant-audit/` records every import rule and every rule repeated
  across five or more of the scoped `AGENTS.md` files removed for #12036.
  `ledger.tsv` is generated by `scripts/verify/audit-agents-invariants.py --write`
  from the `imports-*.tsv` and `clusters.tsv` annotations and the frozen
  `exceptions.tsv` pairs; never hand-edit it.
  `go/internal/invariants` enforces the ledger's import bans (gate
  `agents-invariants`).

## Baselines, CI, and Generated Subdirectories

- `specs/baselines/trivy-skip-dirs.txt` is the authoritative list of directories
  the Trivy filesystem scan skips (`#` comments carry per-directory rationale).
  `scripts/lib/common/trivy-skip-dirs.sh` reads it for both
  `scripts/dev/trivy-fs-local.sh` and `.github/workflows/security-scan.yml`
  (#5925), enforced by `go/tools/internal/cigates` (`checkTrivySkipDirsParity`).
- `specs/baselines/` also holds burn-down baselines (`agent-doc-refs-baseline.tsv`,
  `gate-fix-hint-baseline.txt`, `go-deadcode-baseline.v1.txt`,
  `go-mutation-baseline.v1.txt`, `remote-validation-baseline.txt`,
  `remote-validation-frozen.txt`), shard weights (`go-race-shard-weights.tsv`),
  and docs-set/lockstep manifests (`ci-docs-set-patterns.txt`,
  `ci-docs-lockstep-paths.txt`).
- `specs/ci/` holds the CI gate registry fragments (`gates.d/`), PR workflow
  planner specs (`pr-workflows.d/`), live-test ledger shards (`live-tests.d/`),
  and pinned CI image digests (`images.v1.json`). The root `ci-gates.v1.yaml`
  and `live-tests.v1.yaml` index those shards.
- `specs/generated/` holds generated contract shards and reports; see
  `specs/generated/README.md`.

Treat edits here as contract changes. Update matching docs and verification in
the same PR.
