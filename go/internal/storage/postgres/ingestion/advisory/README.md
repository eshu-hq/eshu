<!-- SPDX-License-Identifier: MIT -->
<!-- Copyright (c) 2025-2026 eshu-hq -->

# storage/postgres/ingestion/advisory

Producer-bound capability adapter (`ProtectedPublicAdvisoryAuthority`) and
terminal-failure publish retry (`PublishPublicAdvisoryWithRetry`) for typed
public-advisory generation commits.

## Ownership

- `PublicAdvisoryGenerationAuthority` defines the stage, accepted-batch,
  completion, and post-commit publish capability interface.
- `ProtectedPublicAdvisoryAuthority` invokes the `eshu_security.*_v1` stored
  procedures under a startup-attested role contract.
- `PublicAdvisoryTerminalError` and `PublishPublicAdvisoryWithRetry` bound
  post-commit publication retries under the active claim.

## Dependencies

Depends on `db`, `facts`, `facts/payload`, `internal/pgshared`, and `workflow`.
Never imports `storage/postgres` root or `storage/postgres/ingestion`.

## Telemetry

This leaf emits no metrics or logs directly; terminal failures carry structured
`FailureClass` and `FailureOperation` classifications for workflow control.

## Gotchas / invariants

- Accepted fact batches must not exceed `pgshared.FactBatchSize` (500) or the
  4 MiB protected capability limit.
