# cvss (alias package)

Compatibility import path for the canonical CVSS contract at
`go/internal/contract/model/supply/cvss`. Every exported symbol here is a
`type`/`const`/`var` alias of the contract symbol with the same name, so
existing reducer callers keep compiling unchanged.

New code should import the contract package directly. This package owns no
tables, adds no behavior, and carries no tests beyond the alias-identity
guard (`aliases_test.go`).

See the contract `README.md` for ownership, precedence, scoring sources, and
gotchas.
