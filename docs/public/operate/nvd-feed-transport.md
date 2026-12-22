<!-- docs-catalog
title: NVD feed transport govern and trip
description: Govern the NVD 2.0 JSON feed transport kill switch, read its transport-labeled metrics, and act on the paging trip lines.
type: operate
audience: operator
entrypoint: false
landing: false
-->

# NVD feed transport: governed enable and trip lines

Use this page when you operate the NVD 2.0 JSON feed transport (#10671, PR
#10719).
The feed is a second transport for NVD window claims, not a replacement: the
API stays primary when healthy, and cutover back is automatic — once the cursor
catches up, every window fails feed coverage and the API walk resumes with no
operator action.

## The kill switch

The top-level `nvd_feed_transport` key in the vulnerability-intelligence
configuration gates the feed. It defaults to off until soaked; setting it to
off forces the API walk from the next claim and logs the reason. A value that
is not on or off reads as off (a present-but-unknown value warns), so a typo
can only subtract the feed, never enable it. Nothing flips the switch automatically: an alert
pages, the operator flips.

## What to read at 3 AM

The window claim counters, the duration histogram, and the lag gauge carry
a closed `transport` label (`api`, `feed`, `unknown`); the feed age gauge
(`source`), the guard trips (`failure_class`), and the deadline-short,
mismatch, and meta-unavailable counters carry their own labels. On the feed
path the lag head is the feed horizon, not the server clock.

Satellite-to-host contract (#11287): the satellite stamps `nvd_window_transport`
(`api` or `feed`) into the source snapshot payload; the host folds it onto the
closed set and an absent or non-string stamp reads as `unknown`, never `feed`.
A `feed` series therefore proves a satellite-stamped feed window. Verify with
`sum by (transport) (rate(eshu_dp_vulnerability_nvd_window_claims_total[5m]))`:
after feed-served windows a `transport="feed"` series appears; before the
satellite pin every counted window reads `unknown` (uncounted windows emit
nothing at all).

- `eshu_dp_vulnerability_nvd_window_claims_total` (`transport`, `outcome`):
  which transport served each counted window and how it ended. Never counted:
  pre-satellite host failures, `invalid_claim`, `identity_mismatch`,
  `invalid_result`, `launch_failure`, and `status_record` verdicts, commits
  lost when a newer generation takes the stash slot first, and windows
  dropped when the 256-entry pending stash overflows (the oldest-attempt
  entry is evicted silently, so an evicted window is uncounted and
  invisible).
- `eshu_dp_vulnerability_nvd_window_cursor_advance_total` (`transport`,
  `outcome=advanced|held`): held means the facts committed and the verdict
  held the cursor.
- `eshu_dp_vulnerability_nvd_window_claim_duration_seconds` (`transport`,
  `outcome`): wall time of one window claim, claim start to final outcome.
- `eshu_dp_vulnerability_nvd_cursor_lag_seconds` (`source`, `transport`):
  stored head minus cursor; on the feed path a growing lag means the planner
  or claims are behind the feed horizon.
- `eshu_dp_vulnerability_nvd_feed_age_seconds` (`source`): scrape time minus
  the newest feed meta time a completed claim carried; it keeps growing while
  no claim carries one.
- `eshu_dp_vulnerability_nvd_feed_guard_trips_total`
  (`failure_class=nvd_feed_year_stale|nvd_feed_group_oversize|nvd_feed_probe_failed|other`):
  each trip routed its window to the API walk.
- `eshu_dp_vulnerability_nvd_feed_deadline_short_total`: windows routed to
  the API because under 150 s of claim deadline remained.
- `eshu_dp_vulnerability_nvd_feed_sha256_mismatch_total`: retryable claim
  failures whose feed body did not match its `.meta` digest.
- `eshu_dp_vulnerability_nvd_feed_meta_unavailable_total`: windows that found
  the meta file missing or failing and ran the API; a sustained rate means the
  feed is gone, and the alert on this counter is how you learn that.

## Trip lines: page, then flip

Flip the switch off when either line trips; both are pages, not automatic
flips. "NVD-proxy dirty rows" means dirty-log rows written after the enable
whose `advisory_id` starts with `CVE-` (OSV rows also carry CVE ids, so the
proxy over-counts and trips early — the safe direction).

- More than 15,000 NVD-proxy dirty rows an hour in two consecutive hourly
  samples.
- The oldest dirty-log row is over 96 h. Compare against the pre-enable
  baseline before acting: the OSV/GHSA backlog was ~58 h old at measurement,
  so compare against your own pre-enable baseline, not this number — a
  pre-existing backlog is not a trip.

Re-enable only when the oldest dirty-log row is under 48 h, then record six
hourly samples. The #10706 bars stay soak bars, and the 2026-11-12 soak bar
applies unchanged.

### Closing an open NVD baseline trip latch

Once six consecutive quiet hourly samples (oldest dirty age under 48 h) have
accrued since the trip opened, close the durable baseline trip latch through
the audited admin route `POST /api/v0/admin/nvd-baseline-trip/close` (#11135):

```bash
curl -fsS -X POST \
  -H "Authorization: Bearer ${ESHU_API_KEY}" \
  -H "Content-Type: application/json" \
  -d '{
    "baseline_run_id": "<baseline-run-id>",
    "reason": "six consecutive quiet hourly samples observed; safe to re-enable",
    "actor": "<operator-id>"
  }' \
  "https://<eshu-api-host>/api/v0/admin/nvd-baseline-trip/close"
```

- `200 OK` (`status: "closed"`, `outcome: "cleared"`): the open trip latch was
  cleared and its pace streak reset to zero (`30m` starting interval). Emits
  `eshu_dp_nvd_baseline_trip_transitions_total{transition="closed"}`, a
  `governance_audit_events` allowed record attributing `actor`, and an `INFO`
  `admin.nvd_baseline_trip.close` log.
- `200 OK` (`status: "nothing_to_close"`, `outcome: "nothing"`): the run has
  no open trip (already shut or no latch row yet); nothing changed and no trip
  transition counter is incremented.
- `422 Unprocessable Entity` (`status: "refused"`, `outcome: "refused"`): the
  trip is still open and has not accrued six consecutive quiet hourly samples
  under 48 h oldest-dirty age. Emits
  `eshu_dp_nvd_baseline_trip_transitions_total{transition="close_refused"}`, a
  denied governance audit record, and a `WARN` log. Wait for the remaining
  quiet hourly samples before retrying.
- `409 Conflict`: another writer moved the latch revision between read and
  compare-and-swap (`ErrNVDBaselineTripLatchConflict`); retry the same POST.
- `400 Bad Request` / `403 Forbidden`: missing `baseline_run_id`, `reason`, or
  `actor`, unknown JSON field, or caller lacks an admin (all-scopes) token.

### Pausing and resuming the NVD baseline loader

Operators can pause, inspect, and resume an NVD historical baseline run at its
current checkpoint position without editing deployment config or redeploying
(#10829). Controls are backed by the single-writer per-run row in
`vulnerability_nvd_baseline_controls` (migration 551), written exclusively by
the admin HTTP routes:

- `POST /api/v0/admin/nvd-baseline/pause`: sets `paused=true` for
  `baseline_run_id` (requires `baseline_run_id`, `reason`, `actor`). While
  paused, the coordinator holds strictly at the stored checkpoint position and
  emits the closed hold reason `baseline_paused` without losing or advancing
  state. Repeating pause on an already-paused run is idempotent
  (`status: "already_paused"`, `changed: false`).
- `POST /api/v0/admin/nvd-baseline/resume`: clears `paused=false` so the
  coordinator continues planning from that exact checkpoint position (requires
  `baseline_run_id`, `reason`, `actor`). Repeating resume on an unpaused run
  returns `status: "not_paused"`, `changed: false` and writes nothing.
- `GET /api/v0/admin/nvd-baseline/status?baseline_run_id=<id>`: inspects the
  current pause state (`state: "paused" | "running"`, `hold_reason`,
  `paused_at`, `resumed_at`, `reason`, `actor`, `revision`, `updated_at`).

Use the CLI subcommands with an admin token:

```bash
eshu admin nvd-baseline pause --run-id <baseline-run-id> --reason "keyed winners latency elevated" --actor <operator-id>
eshu admin nvd-baseline status --run-id <baseline-run-id>
eshu admin nvd-baseline resume --run-id <baseline-run-id> --reason "keyed winners latency recovered" --actor <operator-id>
```

Operator pause telemetry:

- `eshu_dp_nvd_baseline_paused`: unlabeled gauge (`1` while paused, `0` while running).
- `eshu_dp_nvd_baseline_plan_holds_total{reason="baseline_paused"}`: incremented on every baseline plan tick held by the operator pause control.
- `eshu_dp_nvd_baseline_control_transitions_total{action="paused"|"resumed"}`: incremented on applied admin pause/resume transitions, paired with `governance_audit_events` and `admin.nvd_baseline.pause` / `admin.nvd_baseline.resume` structured logs.

## Sunset watch

If NIST announces a retirement date for the 2.0 feeds, the transport's design
changes. That watch is tracked in [#10731](https://github.com/eshu-hq/eshu/issues/10731):
before enabling, check it for the latest read date and sources; if a date
exists, do not enable — write the follow-up that changes the transport first.
