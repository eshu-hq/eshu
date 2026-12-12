# invariants

Repository-wide tests for rules that used to live only in the scoped
`AGENTS.md` files removed for issue #12036. The package has no production
code.

## What it checks

- `TestImportBans` reads `specs/agents-invariant-audit/ledger.tsv` and fails
  when a Go file imports something a ledger row bans. It fails on a row that
  names a package which no longer exists.
- Structural tests cover repeated rules discovered dynamically across the
  repository (with minimum package-count floors): the shape of the AWS
  `runtimebind` packages, graph, storage, reducer, and query imports in AWS
  service packages, cross-service and AWS SDK imports (for every service, not
  only those the ledger lists), every package under `go/cmd/...` staying free
  of `internal/collector/awscloud`, `aws-sdk-go-v2/service/`,
  `aws-sdk-go-v2/config`, and `aws-sdk-go-v2/credentials/stscreds` imports in
  both production and test closures, `//nolint:dirgate` across all
  `go/internal/reducer` subpackages, selection purity across MCP route-contract
  importers, documentation-only namespace packages across `go/`, `init`
  registration across MCP family packages, and builder-only export surfaces
  across projector intent leaves.

- `TestGolangciExclusionsHaveNoDeadPathsAndRespectRatchet`,
  `TestNolintDirectiveRatchet`, `TestGolangciGocriticChecksEnabledAndScoped`, and
  `TestGolangciQueryNoGraphDriverRatchet` keep `go/.golangci.yml` free of dead
  path exclusions, pin `deferInLoop`, `exitAfterDefer`, and `weakCond` enabled
  with shrink-only legacy allowlists, pin the 3-file shrink-only
  `query-no-graph-driver` exemption set (`neo4j.go`, `neo4j_read_policy.go`,
  `graph/rows/shape.go`), and enforce shrink-only ceilings on `exclusions.rules`
  and real `//nolint` directives across `go/`.
- Repository-wide Go hygiene tests enforce no raw `time.Sleep` in production
  files under `go/internal/{queue,reducer,projector}`, no `t.Context()` inside
  `t.Cleanup`, shrink-only allowlists for `compat_*.go` files and
  stdlib-shadowing package names, and no newly orphaned `//go:build` tags
  unreferenced in `.github/workflows/`, `Makefile`, `scripts/`, or
  `specs/live-tests.d/`.

- `TestTelemetryDocsParity` checks that every `eshu_dp_*` metric registered in
  `go/internal/telemetry/instruments*.go` is documented in both
  `docs/public/reference/telemetry/metrics.md` and
  `go/internal/telemetry/README.md`, with a shrink-only allowlist in
  `testdata/telemetry_docs_parity_allowlist.tsv` for pre-existing gaps.

- `TestQueryWriteGraphReadErrorAllowlist` and `TestSnapshotExportSeamPins`
  enforce a shrink-only per-file allowlist for direct
  `querycontract.WriteGraphReadError` callers across non-test Go files under
  `go/` and `sdk/` (0 in migrated `query`, `codequery`, and `impact`; 1 in
  `tracing/server_failure.go`), pin every non-test Go file under `go/` declaring
  or referencing `BeginReadOnlySnapshotSet`, `InvestigateCodeTopic`,
  `FetchCodeSurface`, or `ErrSnapshotExportUnqualified`, and forbid any
  package still calling `querycontract.WriteGraphReadError` from importing
  `codetopicparallel` or referencing those seam symbols.

Every Go file is parsed whatever its build tags, so a tag-gated file cannot
hide a banned import.

- The ledger is rewritten only when the audit files change, so these checks
  run at every head: each `documented:` phrase is still in its file, each
  `gone` rule is still gone, each cited depguard rule still exists with the
  same exempt files, and no `main` package links
  `internal/testutil/postgresproof`. Every Markdown file a `documented:` row
  cites must be in `specs/ci-docs-lockstep-paths.txt`, so a pull request that
  edits only that file still runs these tests.

## Exception pairs

`specs/agents-invariant-audit/exceptions.tsv` lists the exact imports a rule
lets through, each with the commit that added it. `TestImportBans` ignores
only those pairs and fails on one that matches no import. The audit's check
mode requires each evidence commit to be an ancestor of the corpus revision,
so the list cannot grow with later imports. A new line needs a new arbiter
ruling, cited in its pull request.

## When a test fails

The message names the rule id, the removed file the rule came from, and the
`file:line` that breaks it. Fix the import. If the rule is wrong, change its
annotation in `specs/agents-invariant-audit/`, regenerate with
`python3 scripts/audit-agents-invariants.py --write`, and explain why in the
pull request. Never edit the ledger by hand.

## Tests

```bash
cd go && go test -count=1 ./internal/invariants/
```
