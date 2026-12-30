# AGENTS.md — claimplane

## Scope

Files in this directory only. For the surrounding workflow contracts, see
the parent `go/internal/workflow` package docs.

## Instructions

- Keep this package transport-only: no leases, fencing, durable mutation,
  or claim-state caching. Claim state lives in the control plane and
  storage.
- Every RPC needs explicit construction (base URL plus `http.Client`).
  Do not add global clients, default URLs, or environment fallbacks beyond
  the existing `FromEnv` constructor.
- Classify every new failure through the closed error-code set and keep
  redaction on every logged payload. A new RPC without an observe path
  and redaction coverage is incomplete.
- Pacing deferrals belong to the parent workflow package
  (`NewClaimPacingDeferral`); do not duplicate pacing logic here.
