# Extension host: AWS transient carry-forward

`awscarry` keeps an AWS service's facts alive when its loader fails for a
transient reason (eshu-hq/eshu#12471). The AWS collector commits one
generation per account scope for all services. Without this package, a
throttled GuardDuty loader would produce a generation with no GuardDuty facts,
and the reducer would retract every GuardDuty finding and resource as if they
had vanished.

## Decision

```mermaid
flowchart LR
  A["claim's own envelopes"] --> B["DecideSlices"]
  B -->|"no transient slice"| Z["commit own facts only"]
  B -->|"slices"| C["Store.ReadCarrySource"]
  C -->|"no predecessor"| Z
  C -->|"matching rows"| D["rebind via InternalFromSDKFact"]
  D --> E["own + carried facts, one commit stream"]
  D --> F["Store.VerifySourceWriter (in the commit transaction)"]
```

A slice is one `(service_kind, region)` pair. It carries when all of these
hold:

| Condition | Source |
| --- | --- |
| The `aws_warning` decodes through `factschema.DecodeAWSWarning` | `slices.go` |
| `warning_kind` is `loader_failed` and `attributes.effect` is `loader-failed` | `slices.go` |
| `service_kind` is set and `error_class` is `throttled` or `network_timeout` | `transientErrorClasses` |
| The claim has no fact of its own for that service in that region or in `aws-global` | `ownedServiceRegions` |

`access_denied`, `permission_denied`, `not_found`, and `loader_error` never
carry. They are real answers from AWS or a collector defect, and retraction
is the correct result for them.

`testdata/aws_warning_loader_failed_*.json` are byte-identical copies of the
AWS collector's own warning goldens: a throttled loader, and a loader skipped
because the claim budget ran out (`network_timeout`, `error_code`
`ClaimBudgetExhausted`). Both stamp effect `loader-failed`.
`TestDecideSlicesCarriesCollectorLoaderFailedGoldens` decodes each one through
factschema and requires it to carry. When the collector changes what it
emits, copy the new goldens here and rerun that test. The collector builds a
warning's stable key from operation, resource, and effect only, so the two
goldens share one key, and a generation never holds both for one service and
region. Nothing here depends on stable keys being unique across error
classes.

An own `aws-global` row for the failed service blocks a regional slice too.
That assumes a service's `aws-global` rows come from one account-wide pass,
so an own `aws-global` row means the service answered. In
`collector-aws-cloud` at `d391ca3` only the IAM loaders stamp `aws-global`
literally. A future service that emitted regional and `aws-global` rows from
per-region loaders would under-carry: one region's success would block
another region's carry. `TestDecideSlicesOwnGlobalRowBlocksRegionalSlice`
pins the current behavior.

### Golden origins

The warning files are byte-for-byte copies of the collector files. Each
relationship file holds the collector's frozen payload string byte for byte,
plus one trailing newline.

| File | Copied from (`eshu-collector-aws-cloud`) |
| --- | --- |
| `aws_warning_loader_failed_throttled.json` | `testdata/aws_warning_loader_failed_throttled.json` on branch `feat/93-adaptive-retry`, commit `dec5ccd241b45563619da082d594b34d5f5a8fc0` (collector #93, not yet on `main`) |
| `aws_warning_loader_failed_budget_exhausted.json` | `testdata/aws_warning_loader_failed_budget_exhausted.json`, same branch and commit |
| `aws_relationship_s3_bucket_logs_to_bucket.json` | `frozenWave1S3LoggingPayload` in `s3_wave1_parity_test.go` at `main` `d391ca3ddad5c121237ad1dc47f0e93aab99274d` |
| `aws_relationship_iam_role_trusts_principal.json` | `frozenWave1IAMTrust0Payload` in `iam_wave1_parity_test.go` at the same commit |

The collector's parity tests assert that `NewRelationshipFact` produces those
two relationship payloads, so they are what the collector emits.

## Which rows carry

`kinds.go` maps every kind `collector-aws-cloud` produces to the payload
field that names its service: `service_kind` for the `aws_*` kinds,
`aws_relationship` included, and the posture kinds, and `source_service` for
`cloud_security_finding` and `cloud_resource_vulnerability_posture`. A row
carries only when that field equals the failed service and its `region` is
the warning's region or `aws-global`. `kinds_pin_test.go` walks the
fact-kind registry, so a new AWS kind fails the test until someone classifies
it.

`aws_relationship` is the one carried kind whose schema does not declare its
service key. `factschema.EncodeAWSRelationship` flattens
`Relationship.Attributes` into the top level, the collector puts
`service_kind` there, and the schema admits it through
`additionalProperties`. The reader filters on `payload ->> 'service_kind'`
like every other `aws_*` kind. Three tests pin the exception:
`TestCollectorRelationshipGoldensKeepServiceKindTopLevel` decodes the
collector goldens and round-trips them through the typed encoder,
`TestRelationshipSchemaRequiresNonNullRegion` checks the region contract, and
`TestAWSCarryForwardCarriesThrottledRelationshipLive` in `storage/postgres`
carries the s3 golden through the real SQL reader. Carried relationship rows
are copied verbatim, with no decode gate.

Excluded kinds, with the reason recorded in `kinds.go`:

- `aws_warning`: the warning describes the current claim, so it is never
  carried.
- `aws_ssm_host_application`, `aws_ssm_host_platform`: not emitted by the
  live claim path; they follow a per-host capture lifecycle.
- `aws_tag_observation`: no pinned schema.
- `cloud_trusted_advisor_check`, `cloud_trusted_advisor_resource`: the
  payload region is the flagged resource's region or null, never the region
  the `trustedadvisor` loader ran in, so a row cannot be matched to the
  failed loader's slice.

A carried kind's schema must require a non-null `region`, and must declare
its service field unless it is the named `aws_relationship` exception.
`TestCarryableKindsDeclareServiceKeyAndRegion` enforces both. The `aws_*`
schemas keep `service_kind` optional; a row without it never matches a slice
and is not carried.

## Identity and verification

A carried row keeps payload, stable key, schema version, source reference,
`observed_at`, and tombstone flag. It takes a new fact id from
`factenvelope.InternalFromSDKFact` with the new generation, the same formula
the host uses for its own facts. A row whose `(kind, stable key)` the claim
already emitted is skipped. The caller's `Admit` function applies the live
producer grants, so a revoked kind is not carried. When `Admit` reports that
the grants could not be read, `Carry` returns `*GrantReadError` (failure
class `aws_carry_forward_grant_read`, retryable) instead of carrying nothing,
because carrying nothing would retract the failed service.

The source is the scope's newest pending or active generation other than the
claim's own. A carried row from a generation that itself carried is carried
again, so a service that stays throttled keeps its facts until the age bound
below expires it, and `observed_at` shows how old they are. The verification
writer re-checks the source inside the commit transaction, under the scope
row lock. If the source moved, it returns `*SourceChangedError`, which is
retryable, and the whole generation rolls back. It also records one marker
per slice under `aws_carry_forward` in the new generation's payload.

## Age bound

Carry is bounded by age, not by generation count. `CarrierConfig.MaxAge` is
72 hours by default (`DefaultMaxAge`) and the host accepts 1 hour through 720
hours (`MinMaxAge`, `MaxMaxAge`); `NewCarrier` rejects a non-positive value,
so the bound cannot be switched off. The check runs in `Carrier.carry` after
the reader returns, per slice:

- The age is `Now()` minus the oldest `observed_at` among the slice's
  carryable rows: rows that are not already an own fact and that `Admit`
  allowed.
- Strictly more than `MaxAge` expires the slice. Exactly `MaxAge` carries. A
  zero `observed_at` expires, because its age is unknowable.
- A slice carries all of its rows or none. One stale row expires its fresh
  siblings.
- Carried rows keep their original `observed_at`, so a chain of failed claims
  ages from the first observation and cannot extend itself.
- Every carried class is bounded, `throttled` and `network_timeout` alike.
  The provider error code (`ThrottlingException`, `ClaimBudgetExhausted`) is
  logged and never decides anything.
- An expired slice adds no facts and no marker, and arms no verification
  writer. Its rows retract through the normal supersession path, exactly as
  an `access_denied` slice does. Its `aws_warning` stays, the claim commits,
  and `TrustedDeletion` is never set.
- The reader SQL is unchanged. It still returns the rows, so the next failed
  claim after an expiry sees a generation with no rows for the slice and
  reports `no_source_rows`, not `expired`.

`expiry_test.go` pins the boundary, the zero time, the mixed-slice case,
both collector goldens, and the telemetry.
`TestAWSCarryForwardExpiresSliceAfterBoundLive` chains real commits and
expires at +90 hours.

Known limit: expiry retracts the slice's rows through supersession, and the
#7926 successor guard counts the successor's rows against the prior
generation's collector rows. If expired slices held more than half of the
prior generation's collector rows, the successor holds fewer than half and
the guard refuses it: the prior stays active, the claim reports a refused
commit, and nothing newer lands until the service answers or the bound is
raised. Raising the bound only helps while the oldest carried row is at most
`MaxMaxAge` (720h) old. Past that the scope stays wedged until the failed
service answers: the host forwards `TrustedDeletion` only when the component
sets it on its result, and no operator setting on the extension-host path
does. `TestAWSCarryForwardExpiredSliceCanTripSuccessorGuardLive` pins this.

Carry never sets `TrustedDeletion`, and it does not change supersession or
the reducer. The successor guard counts own and carried rows together,
because they arrive in the same stream.

## Telemetry

| Signal | What it shows |
| --- | --- |
| `eshu_dp_aws_carry_forward_slices_total{failure_class, outcome}` | One per decided slice: `carried`, `expired` (the slice outlived the age bound), `no_predecessor`, `no_source_rows`, `grant_denied` (every matching row lacked a live producer grant), or `source_changed`. |
| `eshu_dp_aws_carry_forward_facts_total{failure_class, outcome}` | `carried`: rows handed to the new generation's commit; a `source_changed` on the same slice means they did not commit. `expired`: rows dropped because their slice outlived the bound. `grant_denied`: matching rows the live grants rejected. |
| `eshu_dp_aws_carry_forward_age_seconds{failure_class, outcome}` | Histogram of the oldest carryable row's age, one observation per slice that had source rows, `outcome` `carried` or `expired`. Buckets 1h, 3h, 6h, 12h, 24h, 48h, 72h, 7d, 14d, 30d. A row observed after the host clock records 0, and a slice whose oldest row has no `observed_at` expires with no observation; its log line carries `age_unknown=true` instead of `carried_age_seconds`. |
| Span `collector.aws_carry_forward` | The predecessor read and rebinding for one claim. |
| Log `aws carry-forward slice decided` | Service, region, error class, `error_code`, outcome, source generation, carried count, oldest carried `observed_at`, and for carried and expired slices `carried_age_seconds` and `max_age_seconds` (`age_unknown=true` in place of `carried_age_seconds` when the oldest row has no `observed_at`); expired slices add `expired_fact_count`. |
| Log `aws carry-forward source changed before commit; refusing generation for retry` | Written by the storage verifier. |

## Known limits

- The SSM host and Trusted Advisor kinds are not carried (#12469 ruling K2),
  so a throttled Trusted Advisor loader still retracts its check and
  resource rows.
- Security Hub cross-region aggregated findings are not carried when the
  aggregating region's read fails transiently (#12469 ruling K3). Their
  payload `region` is the region the finding came from, not the aggregating
  loader's region, so the region filter skips them and they retract. This
  false negative predates carry-forward; the follow-up is a "sole-loader"
  carry rule.
- Only the claimed `Source` path carries. The `CommitClaimFacts` lane accepts
  only complete results with no warnings, so it never sees a transient
  `aws_warning`.
