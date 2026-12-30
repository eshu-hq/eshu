# AGENTS.md — commitfacts

## Scope

Files in this directory only. For the `Source` lifecycle, see the parent
`go/internal/collector/extensionhost` package docs.

## Instructions

- Keep this package to HTTP commit delivery: handler, router, admission,
  error classification, and dialing. Collection, scheduling, and durable
  claim state stay in the parent package.
- Handler bounds (body caps, timeouts, planned-ID checks) are pinned by
  tests. Widen a bound only with the proxy-timeout arithmetic written
  down in the change.
- Mirror fixtures must track the parent's scope and freshness mapping.
  A parent mapping change without the mirror update here is incomplete.
- Do not import the parent package: the dependency runs parent into
  child only. Shared helpers belong in the child if both sides need them.
