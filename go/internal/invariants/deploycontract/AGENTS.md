# AGENTS.md — deploycontract

## Scope

Tests in this directory only. For the surrounding invariants rules, see the
parent `go/internal/invariants` package docs.

## Instructions

- Keep this package test-only: do not add production `.go` files here.
  Deploy behavior lives in `deploy/`, `compose/`, and `.github/`; this
  package only pins their contracts.
- Keep every test hermetic: read files from the repository root argument,
  never from the network. A test that needs a live checkout must read
  `ESHU_DEPLOY_CHECKOUT` and fail with the setup instruction when unset.
- Preserve 100% of test cases when consolidating files: `go test -list '.*'`
  before and after must match, and every moved test must pass in this
  directory.
- When a pin legitimately changes (new image, new budget, new hook), update
  the named file and the test's expected value together, and say why the
  old pin is obsolete in the commit message.
- New contract tests belong here, not in `go/internal/runtime`: if the test
  reads a non-Go deploy file, put it in this package.
