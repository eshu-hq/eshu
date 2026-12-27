# exactdeadcode Agent Rules

Scoped rules for `go/internal/storage/localgraph/exactdeadcode/` (extends root
`AGENTS.md`).

- Keep this package stdlib-only and `CGO_ENABLED=0` clean. Never import parent
  package `localgraph`, `gotypecheck`, `runtime/cgo`, `internal/parser`,
  `tree-sitter`, or `internal/collector/{repo,git}`.
- Every `.go` file (including `*_test.go`) must start with the MIT SPDX header
  and stay under the 500-line file cap (`filelength`); keep production functions
  under the 150-line cap (`funlen`).
- Never bypass `CertifyScope` or add flags that force `TruthExact` when any
  blocker, stale `content_hash`, skipped file, non-Go file, module-wide
  `go_linkname`, partial-module gap, empty scope, or truncation is present.
- Never treat `IMPLEMENTS` edges as reachability edges.
- Always treat non-test `file:<path>` `REFERENCES`/`CALLS` edges as Pass 1
  production roots and test `file:<path>` edges as Pass 2 test roots.
- Never report a `TestOnlyConsumers` symbol inside `Report.Dead`.
- Keep `Truth` free of a `Backend` field (`Store` belongs on `Report`).
- Update `doc.go` and `README.md` whenever exported types, constants, blocker
  kinds, or certification clauses change, and verify with
  `bash scripts/verify-package-docs.sh`.
