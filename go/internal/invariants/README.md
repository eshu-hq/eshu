# invariants

Repository-wide tests for rules that used to live only in the scoped
`AGENTS.md` files removed for issue #12036. The package has no production
code.

## What it checks

- `TestImportBans` reads `specs/agents-invariant-audit/ledger.tsv` and fails
  when a Go file imports something a ledger row bans. It fails on a row that
  names a package which no longer exists.
- Structural tests cover a few repeated rules over fixed package sets: the
  shape of the AWS `runtimebind` packages, graph, storage, and reducer imports
  in AWS service packages, cross-service and AWS SDK imports (for every
  service, not only those the ledger lists), `//nolint:dirgate`, selection purity in MCP route
  packages, documentation-only parent packages, `init` registration, and the
  export surface of projector leaves.

Every Go file is parsed whatever its build tags, so a tag-gated file cannot
hide a banned import.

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
