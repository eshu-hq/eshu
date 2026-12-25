# Derived-planner binary contributor rules

Scope: `go/cmd/derived-planner/`. Root `AGENTS.md` rules apply first.

## Invariants

- Use only canonical registered environment variables
  (`ESHU_WORKFLOW_CLAIM_PLANE_URL`,
  `ESHU_WORKFLOW_COORDINATOR_RECONCILE_INTERVAL`, and standard runtime/Postgres
  vars). Never introduce ad-hoc unregistered env vars.
- Keep `main.go` thin: wiring only; put planning logic in
  `go/internal/derivedplanner/...`.
- Never wire direct SQL queries against `workflow_runs`, `workflow_work_items`,
  or `workflow_claims` (preserve `eshu-workflow` ADR-0001).
- Always keep `invariant.SetViolationReporter` wired at startup.
