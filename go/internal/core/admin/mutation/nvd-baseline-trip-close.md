# `nvd_baseline_trip_close` manifest

`nvd_baseline_trip_close` (`POST /api/v0/admin/nvd-baseline-trip/close`,
audits; 3 rows, 19 units, zero write triggers) closes an eligible open NVD
baseline trip latch through `CloseNVDBaselineTrip` (`eshu-hq/eshu#11135`).

| Object | Privilege | Columns | Needed by |
| --- | --- | --- | --- |
| schema `public` | USAGE | | every statement |
| `vulnerability_nvd_baseline_trip_latches` | SELECT | `baseline_run_id`, `consecutive_high`, `open`, `page`, `re_enable_eligible`, `re_enable_samples`, `revision`, `sampled_at`, `soft_quiet_streak` | primary-key latch read and UPDATE predicates (`revision = $9`, `sampled_at <= $7`, `revision + 1`) |
| `vulnerability_nvd_baseline_trip_latches` | UPDATE | `consecutive_high`, `open`, `page`, `re_enable_eligible`, `re_enable_samples`, `revision`, `sampled_at`, `soft_quiet_streak`, `updated_at` | revision-guarded close UPDATE |

## Invariants

- The role holds no `INSERT`, no `DELETE`, no `admin_replay_requests` grant,
  no `SELECT` on `updated_at`, and no `UPDATE` on `baseline_run_id`.
- Absent or already-shut latches answer `200 OK` (`nothing_to_close`) without
  writing, and every stored row enforces `revision >= 1`, so `INSERT` is never
  executed.
- Ineligible open latches (fewer than six consecutive quiet hourly samples)
  answer `422 Unprocessable Entity` (`refused`) with a denied governance audit
  record and `eshu_dp_nvd_baseline_trip_transitions_total{transition="close_refused"}`.
- Concurrent closes serialize on the `revision` compare-and-swap so at most
  one caller clears the trip (`200 closed`) and losers observe `409 Conflict`
  or `200 nothing_to_close`.
- Governance audit rows are written through the separate `Deps.Audit` role
  (`AuditAppendGrants()`), and boot-time schema checks use `SchemaProbeGrants()`.
