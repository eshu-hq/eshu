# Specs

`specs/` holds machine-readable contracts that are consumed by tests and
documentation.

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
  `scripts/verify-evidence-continuity.sh`.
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
  together with the `fact-kind-registry-contracts.d/` family/kind/binding
  shards and catalog pages (producer, disposition, evidence, and
  reducer-binding metadata), `go/internal/facts/fact_kind_registry.generated.go`,
  and `go/internal/facts/FACT_KIND_REGISTRIES.md`. Do not edit any of these by
  hand; regenerate with `scripts/generate-fact-kind-registry.sh`. Enforced by
  `scripts/verify-fact-kind-registry.sh`.
- `replay-depth-requirements.v1.yaml` declares the replay depth-requirement
  taxonomy (C-13, #4366): the retractable graph node types (kept byte-equal to
  `cypher.RetractableNodeEntityLabels()` by a lockstep test), the static
  retractable graph edge types (kept byte-equal to
  `cypher.RetractableEdgeTypes()`), and the reducer drain. The replay-coverage
  gate uses it — plus the fact-kind registry projections and the implemented
  collectors — to require a depth scenario_type per applicable surface
  (delta/fault/ordering/crash/cost) and list the missing pairs. Consumed by
  `go/tools/internal/replaycoverage` and
  `scripts/verify-replay-coverage-gate.sh`.
- `authorization-catalog.v1.yaml` defines the v1 built-in roles, explicit
  action grants, data classes, permission families, bootstrap-owner posture, and
  custom-policy deferral that enrich every generated capability catalog entry.
  See `docs/public/reference/capability-catalog.md`.
- `product-claims.v1.yaml` is the public claim-to-proof ledger for broad README
  and docs prose that a single capability marker cannot prove. It binds source
  `product-claim` markers and whole-line quotes to capabilities, owner paths,
  generated surfaces, deterministic proof, catalog proof signals, semantic
  posture, generated surface counts, and issue state. `mcp-schema-drift.yml`
  checks it as part of the full `go/tools/cmd/capability-inventory -mode docs` scan
  on every PR; `.github/workflows/contracts.yml` (`product-claims`) checks it (plus
  live issue-state verification) through the narrower
  `-mode product-claims`, which shares the same ledger-check code without
  repeating the capability-state/collector-state marker scan the other
  workflow already ran (#4073).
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
  `scripts/verify-capability-budget-proof.sh`.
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
- `trivy-skip-dirs.txt` is the single authoritative list of directories the
  Trivy filesystem scan skips (one per line, `#` comments carry the
  per-directory rationale). `scripts/lib/trivy-skip-dirs.sh` is the single
  shared derivation that reads it and prints the comma-joined value Trivy's
  `--skip-dirs` flag wants; `scripts/dev/trivy-fs-local.sh` and
  `.github/workflows/security-scan.yml`'s `trivy-fs` job both source that
  helper and call it rather than reading the specs file or re-deriving the
  list themselves, so the two scans cannot drift apart the way two
  separately-maintained derivation pipelines could (#5925). Enforced by
  `go/tools/internal/cigates` (`checkTrivySkipDirsParity`).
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
  `v1`). Static extraction scans string literals and same-package string
  constants passed to OTEL constructors, Prometheus-direct `*Opts` structs, and
  runtime gauge writers (excluding `testdata/`, `fixtures/`, `vendor/`, and
  hidden directories); dynamically constructed or runtime-replayed satellite
  metric names (such as `extensionhost.TelemetryReplayer` deltas) are outside
  static extraction scope and documented in each satellite's
  `docs/reference/telemetry.md`. Regenerate with
  `cd go/tools && go run ./internal/devcmd/ci-gates telemetry-registry --repo-root ../.. --write`;
  drift-checked by `telemetry-registry --check` and the `telemetry-coverage`
  gate.
- `agents-invariant-audit/` records every import rule and every rule repeated
  across five or more of the scoped `AGENTS.md` files removed for #12036.
  `ledger.tsv` is generated by `scripts/audit-agents-invariants.py --write`
  from the `imports-*.tsv` and `clusters.tsv` annotations and the frozen
  `exceptions.tsv` pairs; never hand-edit it.
  `go/internal/invariants` enforces the ledger's import bans (gate
  `agents-invariants`).

Treat edits here as contract changes. Update matching docs and verification in
the same PR.
