# textutil

## Purpose

`textutil` holds small, standard-library-only string helpers shared across Eshu
packages so common fallback and normalization logic does not get duplicated in
every parser, collector, coordinator, webhook, and reducer package.

## Ownership boundary

Pure string utilities with zero internal dependencies. It owns no domain types,
I/O, persistence, or protocol semantics, and never imports another
`go/internal` package.

## Exported surface

- `FirstNonEmpty` — returns the trimmed text of the first non-blank string, or
  `""` when every argument is blank.

See `doc.go` for the full godoc contract.

## Dependencies

None outside the Go standard library (`strings`).

## Telemetry

None.

## Gotchas / invariants

- `FirstNonEmpty` returns `strings.TrimSpace(v)`, not the raw untrimmed input.
  Callers that check for non-blank text while intentionally preserving leading
  or trailing whitespace must keep untrimmed semantics locally.

## Related docs

- `docs/public/reference/source-layout.md`
