# Deploy extraction census

## Purpose

This package owns the `eshu-deploy` extraction census for: the
inventory of deployment assets (Helm chart, Compose overlays, GitOps
examples, deployment defaults, compatibility matrix) that moved to
`eshu-hq/eshu-deploy`, and the contract tests that pin the frozen census
record plus the living core-owned boundary against the pinned
eshu-deploy checkout.

## Ownership boundary

Owns the census record
(`go/tools/internal/deploy/testdata/8871-eshu-deploy-census.md`), the deploy
contract record
(`go/tools/internal/deploy/testdata/8871-eshu-deploy-contract.md`), and their
contract tests only. Does not own the chart, the compose files, the
release pipelines, or the schema-bootstrap implementation — those live
with their respective owners (`eshu-hq/eshu-deploy`,
`.github/workflows/`, `go/cmd/bootstrap-data-plane`). After the
in-tree removal, the record-prose tests pin the frozen evidence and the
boundary test reads the chart from the pinned eshu-deploy checkout
(`ESHU_DEPLOY_CHECKOUT`); the runtime contract tests in
`go/internal/runtime` repoint at the same checkout.

## Exported surface

None. This is a test-only package; the contract is the census record plus
the `TestExtraction*` tests.

See `doc.go` for the full godoc contract.

## Dependencies

- `gopkg.in/yaml.v3` — parse `values.yaml` and `values.schema.json`
  without duplicating the chart's value gate.

## Telemetry

None. Census tests emit no metrics, spans, or logs beyond `go test`
output.

## Gotchas / invariants

- The census `## Counts` section is frozen extraction evidence, not a
  live tree assertion: `TestExtractionCensusRecordNamesSourceFamilies`
  pins the record's prose with `strings.Contains` checks (source
  families plus the contract anchors), and the tree assertions that
  counted the in-tree deploy surface were removed with that surface.
  Keep the count lines as historical record; do not re-add tree
  counting without restoring a checkout to count against.
- The census file is a lockstep docs input: it is registered in
  `specs/baselines/ci-docs-lockstep-paths.txt`, `go/tools/internal/cigates/dorny/docsset.go`,
  and the three workflow `lockstep` filters.
- The core image uses an explicit moving tag plus release-automation
  promotion (`promote-moving-tags`); only the bundled collector defaults
  are digest-pinned. Do not "fix" the tag policy in the census — record
  it.

## Related docs

- `docs/internal/design/eshu-ecosystem-repository-migration.md`
- `docs/public/deploy/kubernetes/runtime-parity-matrix.md`
- [eshu-deploy `helm/eshu/README.md`](https://github.com/eshu-hq/eshu-deploy/blob/main/helm/eshu/README.md) (moved out of this repo)
