# SSM host OS EOL classifier

## Purpose

Deterministically classifies EC2 managed host operating system lifecycles
(`platform_name` and `platform_version`) into closed EOL statuses (`eol`,
`support-ending`, `supported`, `unknown`) for `GET /api/v0/cloud/ssm-host-inventory`
and `GET /api/v0/cloud/ssm-host-inventory/summary` (`#12458`, Refs `#12453`).

## Ownership boundary

Pure in-memory OS lifecycle classification and host platform matching helpers.
Contains no I/O, database, or HTTP dependencies.

## Exported surface

- `StatusEOL`, `StatusSupportEnding`, `StatusSupported`, `StatusUnknown`
- `Assessment`, `Classify`, `ClassifyPlatforms`, `MatchesPlatformFilter`

## Telemetry

No metrics or spans emitted; callers record request telemetry at the HTTP
handler boundary.
