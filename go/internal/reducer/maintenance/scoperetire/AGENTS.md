# AGENTS.md — go/internal/reducer/maintenance/scoperetire

Scoped contributor rules for the standalone scope retirement runner (#12770):

- Never import the parent `go/internal/reducer` package; keep interfaces local.
- Always run Neo4j scope retraction BEFORE the Postgres purge so captured
  tombstone state remains resumable across retries.
- Never log raw operator reason strings; log `scope_id_hash` and bounded
  failure classes.
- Keep `Run` responsive to context cancellation and preserve lease fencing on
  every state transition.
