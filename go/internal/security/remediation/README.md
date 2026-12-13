# Package `remediation` (`go/internal/security/remediation`)

## Purpose

Implements the Wave 2C remediation progress engine (`eshu-hq/eshu#12457`, Refs
`#12453`) over the `cloudposture` read models introduced in `#12454`:

1. **Scan-lapse-safe longitudinal vulnerability diffing** comparing daily
   `cloud_vulnerability_snapshots` baselines against current active findings
   (`cloud_vulnerability_findings`) and per-resource scan coverage
   (`cloud_vulnerability_posture_current`), or against a second explicit
   snapshot date.
2. **Deterministic bidirectional Jira `WorkItem` correlation and automated
   ticket verification** cross-checking Jira ticket lifecycle states against
   live cloud posture, findings, Trusted Advisor checks, and optional IaC Launch
   Template AMI patch regression signals.

## Ownership boundary

Owns domain evaluation, diff classification, scan-lapse guarding, deterministic
Jira target correlation, verification verdict computation, and Wave-3-ready
report assembly (`ProgressService.Evaluate`).

- Postgres DDL and SQL stores belong to
  `go/internal/storage/postgres/cloudposture`.
- HTTP API handlers and MCP tool schemas (`get_security_remediation_progress`,
  `#12458`) belong to `go/internal/query` and `go/internal/mcp`.

## Exported surface

- `ProgressService`, `NewProgressService`, `Config`, `ProgressRequest`,
  `ProgressReport`
- Narrow reader ports: `SnapshotReader`, `PostureReader`, `FindingReader`,
  `AccountMetadataReader`, `TrustedAdvisorReader`, `WorkItemReader`,
  `RegressionReader` (concrete `*cloudposture.SnapshotStore`,
  `*cloudposture.PostureStore`, `*cloudposture.FindingStore`,
  `*cloudposture.AccountMetadataStore`, and `*cloudposture.TrustedAdvisorStore`
  satisfy their respective ports directly)
- Diff types & enums: `FindingIdentity`, `FindingDelta`, `DeltaClassification`,
  `DiffCounts`, `AccountRollup`, `ResourceTypeRollup`, `SeverityRollup`,
  `ScanLapseWarning`, `ComputeVulnerabilityDiff`
- Correlation & verification types: `WorkItem`, `WorkItemFromFactRecord`,
  `WorkItemFromFactEvidence`, `AMIRegressionSignal`, `MatchStatus`,
  `TicketCorrelation`, `TicketVerdict`, `TicketVerification`,
  `UnticketedExposure`, `CorrelationSummary`, `VerdictSummary`,
  `CorrelateWorkItems`, `VerifyTickets`
- Typed sentinel errors: `ErrInvalidConfig`, `ErrInvalidRequest`, `ErrStoreRead`

See `doc.go` for the full godoc contract.

## Classification truth tables

### Longitudinal diff buckets

| Bucket | Baseline | Current | Scan coverage & inventory condition | Counted as remediated? |
| --- | --- | --- | --- | --- |
| `patched_on_active_resource` | Present | Absent | Resource present in active posture, `scan_status == ACTIVE`, `truncated == false`, fresh `last_scanned_at >= baseline` | Yes |
| `closed_resource_replaced_or_retired` | Present | Absent | Resource absent from active posture, sibling resource(s) in `(provider, source_service, account_id, region, resource_type)` have fresh, non-truncated `ACTIVE` scans | Yes |
| `closed_scan_stopped_unverified` | Present | Absent | Resource `scan_status != ACTIVE`, or `truncated == true`, or missing/stale `last_scanned_at`, or no active sibling coverage in scope, or baseline/query truncated | **Never** (emits `ScanLapseWarning`) |
| `newly_introduced` | Absent | Present | Active finding in current state | No |

### Automated Jira ticket verification verdicts

| Verdict | Condition |
| --- | --- |
| `AMBIGUOUS_TARGET` | Label, alias, repo, or fleet matched multiple distinct accounts/resources without a disambiguating ID. |
| `REGRESSED_BY_IAC` | Ticket was Done/patched or targeted an AMI/fleet and an active Launch Template AMI regression reverted the matched fleet/account. |
| `DONE_WITH_REMAINING_CRITICALS` | Ticket is Done/Closed/Resolved, but live findings/posture still show open `CRITICAL` findings or targeted CVE / Trusted Advisor findings. |
| `DONE_WITH_REMAINING_FINDINGS` | Ticket is Done/Closed/Resolved, 0 criticals, but non-critical open findings remain in ticket scope. |
| `SCAN_LAPSED_UNVERIFIED` | Ticket is Done/Closed/Resolved with 0 observed open findings, but scan coverage in target scope is lapsed, truncated, stale, or missing. |
| `VERIFIED_DONE` | Ticket is Done/Closed/Resolved, 0 open findings in ticket scope, and scan coverage is active, fresh, and non-truncated. |
| `UNASSIGNED` | Ticket is open with no assignee while open findings remain, or a high/critical cloud target has no assigned Jira ticket (`UnticketedExposures`). |
| `STALLED_IN_PROGRESS` | Ticket is open with an assignee, unchanged at or beyond `StallThreshold` (default 14 days), and open findings remain. |
| `IN_PROGRESS_ACTIVE` | Ticket is open and actively progressing within the stall threshold (or awaiting closure after findings cleared). |

## Dependencies

Depends only on the Go standard library, `go/internal/clock`,
`go/internal/storage/postgres/cloudposture`, and leaf schema types in
`sdk/go/factschema/workitem/v1`. Does not import `internal/query`,
`internal/reducer`, or `cmd/`.

## Telemetry

`ProgressService.Evaluate` emits one structured `slog.InfoContext` summary log
(`remediation.progress.evaluated`) recording baseline/current counts, verified
remediation counts, scan-lapse unverified counts, returned and total warning
counts, warning truncation state, matched/ambiguous ticket counts, and overall
truncation state.

## Gotchas / invariants

- `VerifiedRemediationRate` uses `BaselineCount` as its denominator (never
  subtracting lapsed findings), so scan lapses can never inflate percentages.
- Redacted Jira `work_item.record` facts preserve `assignee_present: true` with
  an empty `assignee` string; `WorkItem` honors `AssigneePresent` so redacted
  assigned tickets are never misclassified as `UNASSIGNED`.
- Standalone collector-redacted `work_item.record` facts redact `Summary`,
  `Assignee`, `Reporter`, `SelfURL`, and `SourceURL` to `""` and carry no
  `Labels`, `Components`, `Description`, or `StatusCategory`. Passing them to
  `WorkItemFromFactRecord` yields `MatchUnlinked` until joined with
  `work_item.status_metadata` and `work_item.external_link` via
  `WorkItemFromFactEvidence` (which populates `StatusCategory` and durable
  `LinkedRepositoryIDs` for deterministic repository correlation) or populated
  work-item metadata from `#12458`'s `WorkItemReader`.
- Unknown custom workflow statuses without a `StatusCategory` fail closed in
  `isWorkItemDone` (never treated as Done from a stale `ResolvedAt`); fallback
  to `ResolvedAt` applies only when both `Status` and `StatusCategory` are
  blank.
- All result slices (`Deltas`, `ByAccount`, `ByResourceType`, `BySeverity`,
  `ScanLapseWarnings`, `TicketVerdicts`, `UnticketedExposures`) are sorted
  deterministically and bounded by configurable limits (`MaxDeltas`,
  `MaxTickets`, `MaxScanLapseWarnings`, `MaxAccounts`, defaulting to
  `DefaultMaxDeltas`, `DefaultMaxTickets`, `DefaultMaxScanLapseWarnings`,
  `DefaultMaxAccounts`, plus optional `Section` slice targeting) with explicit
  `Truncated`, `TotalScanLapseWarnings`, `ScanLapseWarningsTruncated`, and
  `Truth.TruncationReasons` reporting.

## Verification

```bash
(cd go && GOTOOLCHAIN=go1.26.12 go test -race -count=1 ./internal/security/remediation/...)
bash scripts/verify-package-docs.sh
```
