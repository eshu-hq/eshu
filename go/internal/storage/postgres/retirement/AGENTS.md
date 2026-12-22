# storage/postgres/retirement — scoped rules

- This leaf must never import the parent `postgres` package; depend only on
  `internal/storage/postgres/db` and the standard library.
- Every post-claim mutation keeps the full lease guard
  (`readmitted_at IS NULL`, `state = 'running'`, `lease_owner`,
  `lease_epoch`). Dropping any arm reopens stale-owner writes after
  takeover; the live takeover test must stay green.
- Claim selection stays one statement with `FOR UPDATE SKIP LOCKED`; do not
  split select and update, and do not serialize claimers to fix contention.
- New claimable states or due predicates need a live PG proof plus the
  doc.go/README contract updated in the same change.
