# CLI Admin

## Purpose

`admin` holds the logic behind the `eshu admin` command tree. Two unrelated
groups of operations share the directory because they share the command
prefix, not because they share a mechanism:

- **Work-item administration** — which admin HTTP endpoint each subcommand
  calls, what request body it sends, and the `--reason` / idempotency-key
  rules on replay.
- **Bootstrap credential** — opening the sealed one-time admin credential
  envelope (`eshu admin initial-credential`) and regenerating it
  (`eshu admin reset-initial-credential`), each with a durable
  governance-audit event.

## Ownership boundary

This package owns *what to ask for*. It does not own process wiring: reading
cobra flags, building the `*APIClient`, opening Postgres, resolving the
data-encryption keyring, printing, or mapping errors to exit codes. All of
that stays in `go/cmd/eshu-admin/admin.go`, because `go/cmd/eshu-admin` is
`package main` and nothing can import it.

What that boundary means concretely, verified against the non-test source:

- **Environment variables read: none.** No non-test file imports `os`. The
  names that do appear in the source, none of them read here, are
  `ESHU_AUTH_SECRET_ENC_KEY`, `ESHU_AUTH_BOOTSTRAP_MODE`, and
  `ESHU_ADMIN_USERNAME`/`PASSWORD` in operator-facing error strings, and
  `ESHU_POSTGRES_DSN` in comments only.
  `go/cmd/eshu-admin/admin.go` reads `ESHU_POSTGRES_DSN`
  directly and hands `os.Getenv` to `secretcrypto.KeyringFromEnv`, which is
  what reaches the encryption-key variables. The same holds transitively for the call paths this
  package reaches — `query.IdentityHash`, `secretcrypto`'s `Seal`/`Open`/
  `EnvelopeKeyID`, `governanceaudit`, `pgstorage.IdentitySubjectStore` and
  `auditstore.GovernanceAuditStore` methods used here contain no
  environment read either.
- **Binaries executed: none.** No `os/exec` import, so `PATH` is never
  consulted.
- **Files written or read: none.** Nothing here creates, opens, or writes a
  file, and nothing calls `os.MkdirTemp`/`os.CreateTemp`, so `TMPDIR` is
  never consulted. (`keyring.Open` decrypts an envelope; it is not a file
  open.)
- **`Client` errors are returned verbatim.** They already read as operator
  guidance — `API error 404: <body>` for an HTTP status, or
  `request failed: Post "http://host/path": dial tcp …` for a transport
  failure — and `cmd/eshu-admin` prints them straight to stderr. Each carries a
  `//nolint:wrapcheck` rather than a wrap that would print the context twice.
  What makes them reportable is the `Client` interface, not a lost exemption:
  `wrapcheck` flags an error returned from an *interface* method, and the
  same call in `package main` went to the concrete same-package
  `(*APIClient).Post`, which it never flags. Measured — `wrapcheck` over the
  pre-extraction tree with every exemption removed reports 364 issues under
  `go/cmd/eshu-admin` and zero on any admin file, and putting `go/cmd/*` back into
  `ignore-package-globs` still leaves all nine here, since this package is
  not under `go/cmd/`.
- **Network calls: none of its own.** HTTP requests go through the `Client`
  interface the caller supplies; Postgres statements go through the
  `pgstorage.ExecQueryer` the caller supplies. Base URL, API key, timeout,
  TLS, and proxy behavior (`HTTP_PROXY`/`HTTPS_PROXY`/`NO_PROXY`, honored by
  `http.DefaultTransport`) are all properties of `cmd/eshu-admin`'s `*APIClient`,
  decided there.
- **Printing: none.** Functions return values and errors; the wrapper
  renders them.
- **Randomness:** `crypto/rand` backs the replay idempotency key, the
  replacement password and recovery code, and the replacement MFA factor id.
  `bcrypt.GenerateFromPassword` draws its salt from the same source.

Two test files are the deliberate exception to that boundary:
`credential_test.go` and `credential_audit_test.go` read
`ESHU_POSTGRES_DSN` to decide whether to skip their real-Postgres proofs,
and `credential_test.go` also calls `t.Setenv` for `ESHU_POSTGRES_DSN` and
`ESHU_AUTH_SECRET_ENC_KEY`. `credential_invariant_test.go` reads no
environment and needs no database.

## Exported surface

Work-item side, all taking a `Client` and returning the decoded response
body as `any`:

| Function | Input struct | Endpoint |
| --- | --- | --- |
| `Reindex` | `ReindexInput` | `POST /api/v0/admin/reindex` |
| `TuningReport` | — | `GET /api/v0/admin/shared-projection/tuning-report` |
| `ListWorkItems` | `ListWorkItemsInput` | `POST /api/v0/admin/work-items/query` |
| `ListDecisions` | `ListDecisionsInput` | `POST /api/v0/admin/decisions/query` |
| `Replay` | `ReplayInput` | `POST /api/v0/admin/replay` |
| `DeadLetter` | `DeadLetterInput` | `POST /api/v0/admin/dead-letter` |
| `Skip` | `SkipInput` | `POST /api/v0/admin/skip` |
| `Backfill` | `BackfillInput` | `POST /api/v0/admin/backfill` |
| `ListReplayEvents` | `limit int` | `POST /api/v0/admin/replay-events/query` |
| `Retire` | `RetireInput` | `POST /api/v0/admin/repository-retirements` |
| `ListCollectorFailures` | `ListCollectorFailuresInput` | `POST /api/v0/admin/collector-failures/query` |
| `AcknowledgeCollectorFailure` | `AcknowledgeCollectorFailureInput` | `POST /api/v0/admin/collector-failures/acknowledge` |
| `PauseNVDBaseline` | `NVDBaselineControlInput` | `POST /api/v0/admin/nvd-baseline/pause` |
| `ResumeNVDBaseline` | `NVDBaselineControlInput` | `POST /api/v0/admin/nvd-baseline/resume` |
| `NVDBaselineStatus` | `baselineRunID string` | `GET /api/v0/admin/nvd-baseline/status` |

The request-body keys of every function above are the keys the mounted
handler reads, not names the CLI picked. The handlers decode bodies leniently,
so an unknown key is dropped instead of rejected: a misnamed key makes a
required-field check answer 400, or silently widens a list filter.
`handler_contract_test.go` (`TestCLIAdminBodiesMatchHandlerContract`) holds
that: it checks every marshaled key against the route's OpenAPI request
schema, then posts the body through the mounted production handler and asserts
what the store port received. When a handler gains or renames a field, update
the input struct and this test together.

Credential side:

- `RetrieveInitialCredential`, `ResetInitialCredential` — take an open
  `pgstorage.ExecQueryer` and a resolved `*secretcrypto.Keyring`, return a
  `BootstrapCredentialPayload`
- `ReopenSetup` — clears `setup_completed_at` on the bootstrap credential row
  when both `allowReopen` (`ESHU_AUTH_SETUP_REOPEN=true`) and `confirm`
  (`--confirm`) are true, appending a durable `setup_reopened` /
  `setup_reopen_denied` / `setup_reopen_failed` governance audit event and
  surfacing any audit-append error. When `ESHU_SETUP_TOKEN[_FILE]` is not
  configured, operators run `eshu admin reset-initial-credential --username
  <current-username>` next to issue a fresh bootstrap credential and complete
  setup in the `/setup` wizard — they must **not** sign in via `/login` with the
  reset credential, because `/login` consumes and re-seals the bootstrap
  credential.
- `BootstrapCredentialPayload` — the plaintext bundle (username, password,
  recovery code) sealed inside the credential envelope

Shared:

- `Client` — the two-method (`Get`, `Post`) view of `cmd/eshu-admin`'s
  `*APIClient`, declared here at the point of use so this package never
  depends on the CLI's process-level client type

The audit helpers and their four reason codes are deliberately unexported:
they are reached only through `RetrieveInitialCredential` and
`ResetInitialCredential`, so an admin credential operation cannot happen
without its audit event. `credential_invariant_test.go` is what holds that:
it drives both exported functions against a fake connection and reads the
audit `INSERT` back out, on the success path and the failure path.

See `doc.go` for the godoc-rendered contract.

## Dependencies

- `internal/storage/postgres` — `ExecQueryer`, `IdentitySubjectStore`, the
  bootstrap tenant/workspace constants, and `ErrBootstrapCredentialNotFound`
- `internal/storage/postgres/governance/audit` — `GovernanceAuditStore`
- `internal/security/cipher` — `Keyring.Seal`/`Open`, `EnvelopeKeyID`,
  `ErrDecrypt`
- `internal/query` — `IdentityHash` and the `GovernanceAuditAppender`
  interface
- `internal/governanceaudit` — the audit event type and its bounded
  decision/actor/scope enums
- `golang.org/x/crypto/bcrypt` — password hashing on reset

Consumed by `go/cmd/eshu-admin` only.

## Telemetry

None. No metrics, spans, or logs are emitted here; these are foreground CLI
operations whose outcome is the command's own output and exit code. The
governance-audit events the credential functions append are durable
compliance rows, not operator telemetry, and are appended fire-and-forget:
an audit failure never fails the credential operation.

## Gotchas / invariants

- **`Replay` refuses a blank `Reason` before any HTTP call**, and its error
  names the `--reason` flag rather than the struct field, because it reaches
  an operator typing a command. Changing that string changes operator-facing
  stderr.
- **A blank `ReplayInput.IdempotencyKey` is filled in, not left empty.** A
  fresh random key per invocation keeps a retried single invocation safe
  without letting two separate invocations collide.
- **Empty string fields are omitted from request bodies — everywhere except
  `Reindex`. Numeric and boolean fields are always sent.** An unset filter
  must not narrow a query, but `limit` and `force` carry the CLI's flag
  defaults. `Reindex` sends `ingester` and `scope` unconditionally, empty or
  not, because the endpoint's defaults are the CLI's (`--ingester` defaults
  to `repository`, `--scope` to `workspace`), so an empty value only arrives
  when an operator types one. `eshu admin reindex --ingester "" --scope ""`
  posts `{"force":true,"ingester":"","scope":""}`. `repositories` is sent
  only when `ReindexInput.Repositories` is not empty, so a workspace reindex
  body is unchanged; `eshu admin reindex --repository <selector>` (repeatable)
  fills it and defaults `--scope` to `repository`.
- **A reset always installs a NEW MFA factor row** rather than reusing the
  old one, so a login racing the reset can never read a factor whose hash
  has not been committed.
- **A reset never touches a TOTP factor** enrolled after bootstrap;
  `ResetBootstrapCredential`'s revocation is scoped to
  `factor_kind='recovery_code'`. The real-Postgres round-trip test asserts
  that against a live row.
- **Audit events carry a key id, never plaintext.** The signatures take only
  a `keyID`, so widening them is the change a reviewer should question.
- **`BootstrapCredentialPayload` is live secret material.** Callers print it
  once and never persist it.
- **`reset-initial-credential` without `--username` is the normal case, not
  an error path.** The flag defaults to empty; `ResetInitialCredential` then
  opens the prior envelope to carry the username forward and only refuses
  when that also fails (already consumed, or sealed under a different key).
- **A nil `ExecQueryer` silently disables the audit appender.** `cmd/eshu-admin`
  always passes an open `pgstorage.SQLDB`, so nothing reaches that branch
  today; it exists because every other governance-audit call site in this
  codebase degrades the same way rather than failing the primary operation.

## Related docs

- `go/cmd/eshu-admin/README.md` — the CLI binary and its subcommand groups
- `docs/public/reference/http-api/status-admin.md` — the admin endpoints this
  package calls. All nine live there; `docs/public/reference/http-api.md`
  became a 175-line index with none of them when split the hub.
