# Code Divergence Core Types and Suppression

## Purpose

Owns the shared code-divergence finding kinds, token floor constants, member
and stat data shapes, and deterministic member-suppression predicates used by
the reducer and Postgres finding storage.

## Ownership boundary

Owns pure domain types (`Kind`, `Member`, `GroupStat`, `DriftedRow`), threshold
constants (`TokenFloor`, `WrapperFamilyMinMembers`, `LargeBodyTokens`,
`MaxMembersPerFinding`), suppression rule names (`Rule*`), and pure suppression
predicates (`SuppressGenerated`, `SuppressVendored`, `SuppressTestFile`,
`SuppressTrivialAccessor`, `SuppressWrapperFamily`). Does not own HTTP query
handlers or graph cohort queries; those live in `eshu-api`.

## Exported surface

- `Kind`, `KindExact`, `KindRenamed`, `KindDrifted` — divergence finding kind constants
- `Member`, `GroupStat`, `DriftedRow` — divergence candidate and persisted finding data shapes
- `TokenFloor`, `RuleBelowFloor`, `RuleGenerated`, `RuleVendored`, `RuleTestFile`, `RuleTrivialAccessor`, `RuleWrapperFamily` — threshold and rule constants
- `SuppressGenerated`, `SuppressVendored`, `SuppressTestFile`, `SuppressTrivialAccessor`, `SuppressWrapperFamily` — deterministic metadata-only suppression predicates

See `doc.go` for the full godoc contract.

## Dependencies

- Standard library only (`path`, `regexp`, `strings`).

## Telemetry

None.

## Gotchas / invariants

- Every suppression predicate reads only member path, name, language, and token count; never source bodies.

## Related docs

- `docs/public/reference/source-layout.md`
