# cursor

## Purpose

End-to-end conformance proofs for generic host-owned collector scope cursors
(`collector_scope_cursors`, `extensionhost.ScopeCursorStore`,
`collector.UnchangedStateClaimedCommitter`, and
`collector.CollectedGeneration.FreshnessSkipStateWriter`).

## Ownership boundary

- `scope_test.go`: fast in-memory conformance suite covering initial
  cursor advance, unchanged zero-fact short-circuit, rotated-token unchanged
  advance, failure/replay hold, concurrent CAS races, and freshness-skip
  seeding.
- `scope_live_test.go`: live PostgreSQL conformance suite
  (`ESHU_POSTGRES_DSN`) exercising the same five scenarios through real
  `postgres.IngestionStore`, `postgres.WorkflowControlStore`, and
  `collectorcursor.Store`.

## Verification

```bash
(cd go && go test -race ./internal/collector/conformance/cursor/... -count=1)
```
