# AGENTS.md — go/internal/query/admin/scoperetirement

Scoped contributor rules for standalone collector scope retirement HTTP routes
(#12770):

- Never add a Neo4j write port here or execute mutating Cypher through
  `GraphQuery.Run`.
- Keep `dry_run` defaulting to `true` and require exact set equality between
  `scope_ids` and `confirm_scope_ids` when `dry_run=false`.
- Keep JSON decoding strict via `querycontract.ReadJSON` (unknown fields and
  trailing bytes rejected).
- Never emit raw `scope_id`, `reason`, or `idempotency_key` in audit events;
  record hashes via `audit.IdentityHash`.
- Never mount both `Mount` and `MountScopeRetirements` on the same mux.
