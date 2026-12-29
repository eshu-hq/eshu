# storage/postgres/identity

Postgres identity-subject store for the user-management schema: users,
provider subjects, local credentials, MFA, invitations, roles, and the
sealed first-run bootstrap credential.

## Purpose

Moves the `IdentitySubjectStore` cluster (schema DDL, local-identity
bootstrap, bootstrap-credential envelope lifecycle, setup reopen, sign-in
policy types, and built-in authorization catalog seeding) out of the
`storage/postgres` root package into a storage leaf. Root
`storage/postgres` re-exports the public types, constants, error values,
and constructors through documented aliases in `aliases_identity.go`, so
existing callers keep their current import path.

## Ownership boundary

This package owns:

- `IdentitySubjectStore`, `NewIdentitySubjectStore`, `EnsureSchema`, and
  `IdentitySubjectSchemaSQL` (`subjects.go`, `local_schema.go`).
- First-owner local identity bootstrap and its hash-only record, invitation,
  password/MFA reset, break-glass, and API-token input types (`local.go`,
  `local_types.go`, `local_helpers.go`, `local_sql.go`, `local_validate.go`,
  `local_mfa_reset_lock.go`).
- Bootstrap credential generation, selection, reset, AAD binding, and
  recovery-code MFA re-enrollment (`bootstrap_credential.go`,
  `bootstrap_credential_sql.go`, `bootstrap_credential_mfa.go`,
  `bootstrap_credential_validate.go`, `setup_seal.go`).
- Sign-in policy row and update types (`sign_in_policy_types.go`).
- Built-in authorization catalog seeding from the conformance capability
  catalog (`authorization_catalog.go`).

It does not own the `IdentityEpochCache` fact-epoch cache, tenant/workspace
record upserts, or the HTTP/auth callers that map these sentinel errors to
responses. Those remain in `storage/postgres` root, the `tenant` leaf, and
the query/API layers.

## Dependencies

- `go/internal/storage/postgres/db` — exec/query and transaction interfaces
- `go/internal/storage/postgres/scalars` — nullable scalar bind values
- `go/internal/storage/postgres/tenant` — tenant/workspace record upsert SQL
- `go/internal/conformance/catalog` — built-in authorization catalog source

This package never imports `go/internal/storage/postgres` root or upward
packages (`reducer`, `projector`, `query`, `app`).

## Telemetry

This package emits no metrics or spans of its own. Callers (bootstrap
seeding and the admin credential CLI) own audit logging for credential
generation, retrieval, and reset outcomes.

## Gotchas / invariants

- Only `SelectBootstrapCredential` may read `sealed_credential`; every other
  statement in `bootstrap_credential_sql.go` treats it as write-only, and a
  hermetic test parses the SQL constants to keep it that way.
- Bootstrap and reset writes take transaction-scoped advisory locks before
  their existence checks, so a racing second bootstrap fails with a typed
  sentinel error instead of inserting a duplicate owner.
- Recovery-code revocation during bootstrap credential reset is scoped to
  `recovery_code`-kind factors; codes owned by a TOTP-kind factor are never
  revoked by this path.
- All secret material is stored hash-only (password, recovery-code, token,
  and subject hashes); the sealed credential envelope is ciphertext sealed
  by the caller before it reaches this package.
- Keep `doc.go` and this `README.md` aligned with the exported contract.
