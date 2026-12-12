# Satellite stderr relay (#9823)

A satellite may fail a claim as `input_limit_exceeded` and print the byte
figures behind it on its stderr record. The wire `Status` cannot carry them
(`DisallowUnknownFields`), so the runner turns them into typed values and the
host logs them on the existing `component extension result` line.

## Decision (the allowlist and its bounds)

- Allowlist: exactly three integer keys, `inflated_bytes`, `budget_bytes`, and
  `compressed_bytes`, read from one JSON stderr line that carries all three as
  non-negative integers. Every other key, every non-JSON line, and any record
  with a missing, null, negative, fractional, overflowing, or string figure is
  dropped whole. The host never holds or logs a satellite string, so a path, an
  image name, or a token cannot reach a log through this relay.
- Gate: two checks, both on result state. A call is parsed
  (`CallResult.InputLimit`) only when its own result state is not `complete` or
  `unchanged`. `ResultRecord.InputLimit` is then set only for a validated SDK
  result, never for a host verdict, and only when the FINAL assembled result
  state is not `complete` or `unchanged`. A partial first page that printed
  figures, followed by a complete page, logs no figures.
- Size bound: at most the first 64 KiB of the stderr buffer is scanned, a line
  over 4 KiB is skipped, and the stderr buffer keeps its existing
  `stderr_limit_bytes` cap.
- Rate bound: no new log line. The figures ride on the one result line each
  claim already writes, so a failed claim adds three numeric fields, not log
  volume. A paged claim keeps the figures of its last call that carried them,
  except that a retryable or terminal continuation verdict page (#10780)
  reports only its own figures, or none, never an earlier page's.
- Not covered: a satellite that exits non-zero still logs only the existing
  `stderr_bytes` and `stderr_truncated` counts, and the legacy single-call
  `RunCollector` path relays nothing. Both production runners use the paged
  path.

## Evidence

No-Regression Evidence: before this change the host parsed no stderr. Command
(from `go/`):

```
go test ./internal/collector/extensionhost -run '^$' \
  -bench 'AttachStderrFigures/(complete|terminal_typical|terminal_full_buffer_no_match)$' \
  -benchtime=200000x -count=3
go test ./internal/collector/extensionhost -run '^$' \
  -bench 'AttachStderrFigures/terminal_full_buffer_bad_json' \
  -benchtime=2000x -count=3
```

Environment: go1.26.10, linux/arm64, no backend. The bad-JSON cases run
2000 iterations because each iteration takes milliseconds.

| Case | ns/op (3 runs) | B/op | allocs/op |
| --- | --- | --- | --- |
| `complete` (state compare, no parse) | 14.2-15.4 | 0 | 0 |
| `terminal_typical` (one-line record) | 1418-1703 | 288 | 9 |
| `terminal_full_buffer_no_match` (64 KiB of lines the `inflated_bytes` prefilter skips) | 78625-80430 | 0 | 0 |
| `terminal_full_buffer_bad_json_short_lines` (64 KiB of `{"inflated_bytes":"x"}` lines, one failed decode each) | 1539589-1724756 | about 934500 | 19943 |
| `terminal_full_buffer_bad_json_long_lines` (16 lines just under the 4 KiB cap, each failing decode) | 170850-181506 | 5248 | 112 |

The full buffer of non-matching lines is the cheapest full scan, not the worst
case: the `bytes.Contains` prefilter skips each line without a decode. The
worst case is a buffer of short lines that carry `inflated_bytes` but fail
`Unmarshal`: about 1.5-1.7 ms, 0.93 MB, and 19943 allocations per call. That
cost is bounded by the 64 KiB scan limit and the 4 KiB line cap, runs once per
non-complete call, next to a process or container launch that the same call
already paid (launch time was not measured here). A complete or unchanged call
costs a state compare. No queue, lease, claim, or graph path is touched.

No-Observability-Change: no new metric or span. The existing
`eshu_dp_component_extension_results_total{failure_class}` still counts failed
claims, and the result log line gains three keys (`telemetry.LogKeys()`),
proven by `TestFailedClaimRelaysAllowlistedFiguresFromSatelliteStderr`.

## Where an operator reads them

The `component extension result` log line's `extension_status.inflated_bytes`,
`extension_status.budget_bytes`, and `extension_status.compressed_bytes` keys,
next to `failure_class`.

## Seed timing relay (#11387)

A satellite that serves an NVD window prints its seed read on the same
stderr channel as one JSON line carrying exactly three integer keys,
`nvd_seed_read_ms`, `nvd_seed_buckets`, and `nvd_seed_bytes`. The host relays
them onto the same `component extension result` line as
`extension_status.nvd_seed_read_ms`, `extension_status.nvd_seed_buckets`, and
`extension_status.nvd_seed_bytes`. The parse reuses every bound above (three
integer keys, no strings, 4 KiB line cap, 64 KiB scan cap, last complete line
wins, hostile lines dropped whole), and the gate is the mirror image: only a
complete FINAL assembled state relays, so a failed, partial, or unchanged
claim never logs seed figures.

### Decision (why log keys, not a metric or status row)

The issue named three candidate surfaces: host log keys, a metric, or a
status row. The relay uses host log keys because it is the only surface that
meets the existing bounds without new machinery: the pinned SDK Result in
`collector@v0.2.0-rc.4` carries no `Log` field, so a satellite diagnostic
Log has no host path and stderr is the only production channel; the
package rule is never to relay a satellite string or add a log line, which a
metric (new instrument and label review) and a status row (recorder and store
change) would both reopen. Integers on the existing line preserve the privacy
bound (the host never holds or logs a satellite string) and add no log volume.
The `nvd_seed_read_ms` / `nvd_seed_bytes` pair is the Bar1 recorded pair
tracked by eshu-hq/eshu#11386: those key names and this surface are its
contract and must stay stable and visible.

## Evidence

No-Regression Evidence: before this change the host parsed no seed record
on the complete path. The full package suite stays green after it
(`cd go && go test ./internal/collector/extensionhost/ -count=1`), including
the pins that the input-limit relay still fires only on non-complete FINAL
state (`TestFailedClaimRelaysAllowlistedFiguresFromSatelliteStderr`,
`TestCompleteAndUnchangedClaimsDoNotRelaySatelliteStderr`) and the new
failing-first seed pins (`TestCompleteClaimRelaysAllowlistedSeedFiguresFromSatelliteStderr`,
`TestNonCompleteClaimsDoNotRelaySeedFigures`,
`TestParseSeedFiguresDropsHostileLines`).

Performance Evidence: the seed parse runs once per complete call, next to a
process or container launch that the same call already paid. Baseline: a
complete call previously cost one result-state compare and no parse.
After, measured on Apple M5 Max, darwin/arm64, no backend
(`cd go && go test ./internal/collector/extensionhost -run '^$' -bench
'ParseSeedFigures' -benchtime=100000x -count=3`):

| Case | ns/op (3 runs) | B/op | allocs/op |
| --- | --- | --- | --- |
| `complete_typical` (one-line seed record) | 526-566 | 72 | 5 |
| `complete_full_buffer_no_match` (64 KiB of lines the `nvd_seed_read_ms` prefilter skips) | 101916-112160 | 0 | 0 |
| `complete_full_buffer_bad_json_short_lines` (64 KiB of `{"nvd_seed_read_ms":"x"}` lines, one failed decode each) | 751941-1046241 | about 840000 | 20969 |

The shape matches the #9823 input-limit evidence: a non-matching buffer is
the cheapest full scan (zero allocs), and the worst case is bounded by the
same 64 KiB scan limit and 4 KiB line cap. Non-complete calls keep paying
only the state compare (`attachSeedFigures` returns before any parse), so
the failure path is byte-identical in cost to before.

Observability Evidence: the three keys land on the existing
`component extension result` line, proven by
`TestCompleteClaimRelaysAllowlistedSeedFiguresFromSatelliteStderr` (exact
integer values on the line, no sentinel content) and pinned in the
`telemetry.LogKeys()` contract test. No new metric, span, worker, queue
domain, or log line: the existing
`eshu_dp_component_extension_results_total` still counts the served claim,
and the seed pair is read off the result log line.

## Bar1 seed-read pin (#11386)

`seed_bar1.go` holds the corrected Bar1 reading as pure predicates over the
relayed `SeedFigures` (`SeedReadMeetsBar1` for decision 1, `SeedReadFitsFloor`
for decision 3), pinned by `TestSeedReadMeetsBar1PinsCorrectedReading` and
`TestSeedReadFitsFloorPinsDeadlineProof` with the QA canary pair (67,303 B)
as the regression case.

No-Regression Evidence (#11386): baseline is the package suite green before
the pin with no Bar1 evaluator in tree; after is `go vet` clean plus the full
`extensionhost` package suite green with the 11 new pin subtests, and a
mutation check proving sensitivity (a rate-only redefinition of the bar fails
exactly the canary small-bucket cases). The predicates have no production
caller — only the tests call them — so no served-claim, parse, or commit path
changes cost or behavior; wiring them into a QA check later is a separate,
reviewed step.

No-Observability-Change (#11386): the predicates return booleans and touch no
metric, span, log line, or status record; the recorded pair still surfaces
only through the existing seed relay above.

## AWS service and posture read timing relay

An `aws` satellite (`eshu-collector-aws-cloud`) emits structured `slog` JSON
lines on stderr for each per-service read (`msg: "service read"`) and, last in
the run, each region's Inspector v2 posture read (`msg: "posture read"`).
Because raw stderr stays inside the runner, the host parses a strict third
allowlist (eshu-hq/eshu#12630) via a bounded streaming scanner and relays the
aggregated figures onto the same `component extension result` log line without
ever holding or logging a raw satellite string:

- `extension_status.aws_service_read_ms`: a JSON object mapping host-canonical
  AWS service names (sorted ascending) to the summed non-negative integer
  `duration_ms` across all accepted `service read` records in the claim
  (covering multi-region and `end_of_pass_retry` reads with saturating `int64`
  addition; emitted when at least one valid `service read` record was parsed).
  Every satellite `service` value is validated against the static host-canonical
  AWS service vocabulary superset (`coordinator/aws/freshness.SupportedServiceKinds()`
  plus collector-only `ssm_host_inventory` and `trustedadvisor`) chosen for
  forward compatibility without relaying arbitrary satellite strings, and is
  replaced with the host constant; unknown services drop the whole record.
- `extension_status.aws_posture_duration_ms`,
  `extension_status.aws_posture_coverage_pages`,
  `extension_status.aws_posture_finding_pages`, and
  `extension_status.aws_posture_rows`: the summed non-negative integer counters
  across all accepted `posture read` records in the claim (emitted only when at
  least one valid `posture read` record was parsed).
- `extension_status.aws_timing_records_dropped`: the non-negative integer count
  of lines whose canonical `"service read"` or `"posture read"` byte token
  appears in the first 4 KiB (`maxStderrRecordBytes`) line prefix and that
  failed strict validation (including oversize lines whose first 4 KiB prefix
  matched the prefilter). Production `slog` emits `"msg"` early without
  `\u0020` escaping; oversize lines where the token appears past 4 KiB, or
  lines with Unicode-escaped `"msg"` tokens, are not counted in
  `aws_timing_records_dropped` and still fail closed without relaying. Omitted
  when zero; emitted even when zero valid timing records survived so satellite
  schema drift surfaces immediately.
- `extension_status.aws_timings_truncated`: boolean `true` when the streaming
  timing scanner exceeded its byte or line bound before stderr ended. Omitted
  when false.

### Strict allowlist and gates

- Exact record keys: `service read` admits only `msg`, `service`, `duration_ms`,
  and the collector's known context keys (`time`, `level`, `account_id`,
  `region`, `pass`, `outcome`, `error_code` as strict JSON strings, plus
  `sdk_retries` as a strict non-negative integer, all immediately discarded
  without retaining strings); `posture read` admits only `msg`, `duration_ms`,
  `coverage_pages`, `finding_pages`, optional `rows`, optional `service` (which
  must equal `"inspector2"` when present), and the collector's known context
  keys (`time`, `level`, `account_id`, `region`, `outcome`, `stop_reason`,
  `error_code`, `cycle_type` as strict JSON strings; `sdk_retries`,
  `cycle_slice_rows`, `cycle_shard_rows`, `cycle_claims`, `cycle_age_seconds` as
  strict non-negative integers; `cycle_complete` as a strict JSON boolean; all
  immediately discarded).
- Fail-closed drop rule: any record with an unknown, duplicate, or case-variant
  key, a missing required key, a non-integer numeric value (negative, leading
  zero, fractional, exponent, string, bool, null, overflowing `int64`, object,
  or array), a wrong JSON type on a discard context key, an unknown or
  non-string service name, a non-`inspector2` `service` on `posture read`,
  trailing JSON junk, or malformed JSON is dropped whole (incrementing
  `aws_timing_records_dropped` when prefilter-matched) without affecting other
  valid lines.
- Streaming size and rate bounds: `eshu-collector-aws-cloud` prints per-service
  `service read` lines throughout the scan and prints Inspector v2
  `posture read` lines last, so a large multi-region claim can exceed the 64 KiB
  raw stderr buffer before posture runs. Raw stderr capture remains capped at
  `stderr_limit_bytes` (default 64 KiB), while `aws` claims tee stderr into an
  O(1)-memory streaming timing scanner bounded at 512 KiB total bytes
  (`maxAWSTimingScanBytes`), 2,048 lines (`maxAWSTimingScanLines`), and 4 KiB
  per line (`maxStderrRecordBytes`). Exceeding either stream bound discards
  further input in O(1) and sets `extension_status.aws_timings_truncated: true`.
  All keys ride on the existing one-line-per-claim result log (no extra log
  lines or metric series).
- Collector-kind and origin gates: the streaming scanner is allocated only when
  `request.Claim.CollectorKind == "aws"` (non-AWS claims leave it nil and never
  scan) and `ResultRecord.AWSReadTimings` is attached only for validated `aws`
  SDK results (all SDK states including `partial` `ClaimBudgetExhausted` and
  `unchanged`, never host verdicts or non-`aws` kinds). Across `v1alpha3` pages,
  per-service durations, posture counters, and dropped counts merge with
  saturating `int64` addition, truncation flags OR, and page 0 timings survive
  snapshot continuation pages; a continuation verdict page replaces earlier
  pages' timings with its own.

### Where an operator reads AWS timings

Filter `component extension result` structured logs on `collector_kind="aws"`
and `extension_status.origin="sdk"` (and optionally
`extension_status.state="partial"` to isolate `ClaimBudgetExhausted` claims).
Read `extension_status.aws_service_read_ms` for the per-service millisecond
breakdown and `extension_status.aws_posture_duration_ms`,
`extension_status.aws_posture_coverage_pages`,
`extension_status.aws_posture_finding_pages`, and
`extension_status.aws_posture_rows` for Inspector v2 posture tail cost. Check
`extension_status.aws_timing_records_dropped` (present only when > 0) for
dropped schema-drift or malformed lines, and
`extension_status.aws_timings_truncated` (present only when `true`) for claims
that exceeded the 512 KiB / 2,048-line streaming scan cap.

### Bounds, parse cost, and non-relayed paths

- Non-relayed paths:
  1. A satellite that crashes, exits non-zero, or is killed by the claim
     deadline returns a runner error and records a `ResultOriginHost` launch
     failure with only `extension_status.failure_reason`,
     `extension_status.exit_code`, and `extension_status.stderr_bytes`; no AWS
     timings are relayed.
  2. The legacy non-paged `RunCollector` path relays nothing; both production
     runners (`ProcessRunner` and `OCIRunner`) run claims through
     `RunPagedCollector`.
- Boundedness and measured scanner cost: on `go1.26.12`, `linux/arm64`
  (`go test -run '^$' -bench=BenchmarkAWSTimingStderrScanner -benchmem -count=1 ./internal/collector/extensionhost`),
  retaining O(1) scanner state (one 4 KiB line buffer plus the bounded static
  service map; non-`aws` claims never construct the scanner):

  | Case | Input stream size | Time (`ns/op`) | Allocated (`B/op`) | `allocs/op` |
  | --- | --- | --- | --- | --- |
  | `typical` (single-claim stderr sample) | 2,508 B (~2.4 KiB) | 60,094 (~60 µs) | 38,138 B/op (~37 KiB/op) | 1,387 |
  | `large_multi_region_100k` (500 `service read` + trailing `posture read`) | 107,769 B (~105 KiB) | 3,170,450 (~3.17 ms) | 1,999,539 B/op (~1.91 MiB/op) | 76,702 |
  | `full_cap_no_match` (512 KiB scanned before truncation, prefilter skips all) | 573,440 B (~560 KiB; 512 KiB scanned) | 586,344 (~0.59 ms) | 336 B/op | 2 |
  | `full_cap_hostile_short_lines` (2,048 × 57 B hostile lines, early fail) | 116,736 B (~114 KiB) | 4,090,438 (~4.09 ms) | 4,046,987 B/op (~3.86 MiB/op) | 100,354 |
  | `full_cap_hostile_512k_last_key` (2,048 × 256 B lines, 255 B JSON + `\n`, fail on last key) | 524,288 B (512 KiB exact cap) | 13,287,152 (~13.29 ms) | 8,264,926 B/op (~7.88 MiB/op) | 313,357 |
