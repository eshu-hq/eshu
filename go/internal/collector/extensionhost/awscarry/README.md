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
  A --> P["DecidePostureCuts"]
  B -->|"no slice, no cut"| Z["commit own facts only"]
  B -->|"slices"| C["Store.ReadCarrySource"]
  P -->|"cuts, posture rows only"| C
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
| The claim has no fact of its own for that service in that region or in `aws-global` — or in any region when `SoleLoader` is true | `ownedServiceFacts` |

### Sole-loader carry (`attributes.claim_regions`, #12482)

When the collector stamps `attributes.claim_regions` on a transient
`loader_failed` warning, `isSoleLoaderWarning` parses it as a non-empty JSON
string array, trims and lowercases each region, and sets `Slice.SoleLoader`
when the distinct set equals `[warning.region]`. Missing, `null`, empty,
non-array, non-string, blank, multi-region, or mismatched values fail closed
to `SoleLoader = false` (preserving the existing payload-region filter). Two warnings for the same `(service, region)` intersect `SoleLoader` so a
non-sole-loader warning never upgrades; for fixed-service account-global kinds
(`trustedadvisor`), `SoleLoader` intersects service-wide across all regions so
any non-sole-loader warning forces `SoleLoader = false` on every slice of that
service and agrees with `NonCarriedFailureObserver`.

For a `SoleLoader` slice:

- Ownership checks across every region: any own fact for that service in any
  region (including `null`/empty region) blocks carry.
- Standard payload-keyed kinds carry every predecessor row of that service
  regardless of payload `region` (preserving Security Hub cross-region
  aggregated findings).
- Sole-loader-only fixed-service kinds (`cloud_trusted_advisor_check` and
  `cloud_trusted_advisor_resource`, whose payloads carry no loader service key
  and have optional/nullable `region`) carry for `trustedadvisor` (including
  the `trusted_advisor` alias) regardless of payload `region`, while staying
  excluded — and covered by `NonCarriedFailureObserver` for the `#12590`
  successor guard — when `SoleLoader` is false.
- A sole-loader `trustedadvisor` warning is skipped by
  `NonCarriedFailureObserver` so an expired sole-loader TA slice cannot bypass
  the `#7926` successor guard; `ssm_host_inventory` remains permanently
  excluded and non-carried even when `SoleLoader` is true.
- Carried markers record `"sole_loader": true` and `aws carry-forward slice decided`
  logs `sole_loader=true`.

`access_denied`, `permission_denied`, `not_found`, and `loader_error` never
carry. They are real answers from AWS or a collector defect, and retraction
is the correct result for them.

`testdata/aws_warning_loader_failed_*.json` are byte-identical copies of the
AWS collector's own warning goldens: a throttled loader, a loader skipped
because the claim budget ran out (`network_timeout`, `error_code`
`ClaimBudgetExhausted`), and a cut posture read (see below). The first two
stamp effect `loader-failed`, and
`TestDecideSlicesCarriesCollectorLoaderFailedGoldens` decodes each one through
factschema and requires it to carry. The third stamps `posture-truncated`, and
`TestDecidePostureCutsReadsCollectorGolden` requires it to make a cut and no
slice. When the collector changes what it emits, copy the new goldens here and
rerun those tests. The collector builds a warning's stable key from operation,
resource, and effect only, so the two loader-failed goldens share one key, and
a generation never holds both for one service and region. Nothing here depends
on stable keys being unique across error classes.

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
| `aws_warning_loader_failed_throttled.json` | `testdata/aws_warning_loader_failed_throttled.json` at collector PR `#116` `601073d9b137299e8494fc7bd4ecd329ed8e27dc` (adds `claim_regions: ["us-east-1"]`; originally `#100`) |
| `aws_warning_loader_failed_budget_exhausted.json` | `testdata/aws_warning_loader_failed_budget_exhausted.json` at the same commit |
| `aws_warning_loader_failed_posture_truncated.json` | `testdata/aws_warning_loader_failed_posture_truncated.json` at the same commit (originally `#109`) |
| `aws_relationship_s3_bucket_logs_to_bucket.json` | `frozenWave1S3LoggingPayload` in `s3_wave1_parity_test.go` at `main` `d391ca3ddad5c121237ad1dc47f0e93aab99274d` |
| `aws_relationship_iam_role_trusts_principal.json` | `frozenWave1IAMTrust0Payload` in `iam_wave1_parity_test.go` at the same commit |

The collector's parity tests assert that `NewRelationshipFact` produces those
two relationship payloads, so they are what the collector emits.

## Posture reads cut short

The collector can cut its Inspector2 posture read at the claim deadline, at the
record budget, or on an error, and still emit the rows it had read
(eshu-hq/eshu#12540). It reports the cut as an `aws_warning` with
`warning_kind` `loader_failed` and `attributes.effect` `posture-truncated`.
The rest of the service answered, so only posture is partial. The finding
reducer writes each generation's posture set as complete, so without a carry it
would prune every resource the cut read did not reach.

`DecidePostureCuts` returns one cut per `(service_kind, region)` such a warning
names, whatever its `error_class`. Only Inspector2 emits posture rows, and the
source read matches `source_service` exactly, so the cut names the canonical
`inspector2` (the legacy `inspector` token and any case map to it) and a
warning naming another service makes no cut. The cut also follows the finding
reducer's warning filter for the claim's scope: a warning for another account
(the reducer quarantines it) or for a service the scope's dedicated slice does
not cover makes no cut, because the reducer would not replace the posture set
for it. To parse the scope the same way, this package imports
`internal/reducer/cloudjoin` (`ParseAWSScopeID`), the one direct collector
import of a reducer package. `DecideSlices` has no such filter: it covers every
service, not only finding services, and at worst carries rows the reducer
would have retracted. A pair that also has a loader-failed slice is left to the slice, which
carries posture rows too. For each cut:

- Only the predecessor's `cloud_resource_vulnerability_posture` rows are read,
  with the reader the slices use.
- Own rows win. A row is skipped when the claim holds its stable key, or a
  posture row for the same resource by the identity the finding reducer keys on
  (`finding.ComputePostureUID`): provider, source_service, account, region,
  resource type, and resource id, with provider, source_service, and region
  compared without case. `TestPostureIdentityMatchesReducerUID` pins the two
  identities together.
- Each row has its own age bound. A row older than the bound, or with no
  `observed_at`, drops; the others still carry.
- A carried row keeps its stored payload, `truncated`, `scan_status`, and
  `observed_at` included.
- The marker names effect `posture-truncated`.

Without the warning nothing is read, and a complete read still prunes.

`testdata/aws_warning_loader_failed_posture_truncated.json` is the collector's
golden for a cut read (eshu-collector-aws-cloud#105); see Golden origins.

### Why the host carries, not the reducer

One posture set feeds two reducer writers: the graph, which retracts posture
nodes absent from the set, and the Postgres posture store, which prunes rows
absent from it. Carrying in the host puts the rows in the generation, so both
writers read one set and cannot disagree, and the carry keeps the age bound and
markers of the slice carry. A reducer rule that skipped pruning whenever a row
is truncated would keep rows with no age bound, and both writers would need the
same exception.

### Two reads, one predecessor

Slices and cuts read different kinds, so a claim with both reads the source
twice. If the two reads name different predecessors, `Carry` returns the
retryable `*SourceChangedError`; one verification writer checks the one
predecessor in the commit transaction.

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
- `aws_ssm_host_application`, `aws_ssm_host_platform`: the live claim path
  emits them under the opt-in `ssm_host_inventory` service, and they are
  excluded by design (#12586, under accepted record #9302).
  `reducer/ssmhost` supersedes per host and type: only a fresh complete
  capture newer than the committed one replaces it. Committed graph truth
  therefore stands through a generation with no host rows, and the host read
  model reports the host `unknown`, or `stale` once the committed capture is
  past its age bound. A carried row would restate a host the claim did not
  admit and make that host read `successful` for a discovery call that
  failed. Per-host denied,
  partial, and stale verdicts emit no rows and never mark a loader failure,
  so carrying the discovery case alone would not cover them. The schemas
  declare no service key, but adding one would not make these kinds
  carryable.
- `aws_tag_observation`: no pinned schema.
- `cloud_trusted_advisor_check`, `cloud_trusted_advisor_resource`: the
  payload region is the flagged resource's region or null, never the region
  the `trustedadvisor` loader ran in, and the payload carries no loader
  service key. They stay excluded on non-sole-loader claims and carry only
  when `Slice.SoleLoader` is true for `trustedadvisor` (#12482).

When the `ssm_host_inventory` discovery call (`DescribeInstanceInformation`)
is throttled or times out, the operator sees the `aws_warning`, one
`aws carry-forward slice decided` record with `service_kind`
`ssm_host_inventory` and outcome `no_source_rows` (or `no_predecessor`), the
matching `eshu_dp_aws_carry_forward_slices_total` point, and host status
`unknown`. That outcome is by design for this service, not a carry failure.
The SBOM host attachment and supply-chain host reads need no carry: they
serve each host's last complete capture from `storage/postgres/facts/ssmhost`
(#12589). `ssm_host_test.go` pins the reason, the schema shape, the slice, and the empty carry;
`TestAWSCarryForwardDropsSSMHostRowsOnDiscoveryThrottleLive` in
`storage/postgres` proves it through the real SQL reader, including a row
with a stray top-level `service_kind`.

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
already emitted is skipped, and a cut also skips a row whose resource the claim
emitted. The caller's `Admit` function applies the live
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
per slice or cut that carried a row, under `aws_carry_forward` in the new
generation's payload.

## Age bound

Carry is bounded by age, not by generation count. `CarrierConfig.MaxAge` is
72 hours by default (`DefaultMaxAge`) and the host accepts 1 hour through 720
hours (`MinMaxAge`, `MaxMaxAge`); `NewCarrier` rejects a non-positive value,
so the bound cannot be switched off. The check runs in `Carrier.carry` after
the reader returns, per slice:

- A slice's age is `Now()` minus the oldest `observed_at` among its
  carryable rows (rows that are not already an own fact and that `Admit`
  allowed), vulnerability posture rows aside.
- Strictly more than `MaxAge` expires. Exactly `MaxAge` carries. A zero
  `observed_at` expires, because its age is unknowable.
- Those rows carry or expire together: one stale row expires its fresh
  siblings, and an expired slice carries nothing.
- Posture rows are bounded one by one by their own `observed_at`, in a live
  slice as in a cut. A cut read leaves one resource's row older than the rest,
  so one row carried by an earlier cut must not expire a service that fails
  later.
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
| `eshu_dp_aws_carry_forward_slices_total{failure_class, outcome}` | One per decided slice or posture cut: `carried`, `expired` (nothing carried and at least one row was past the age bound), `no_predecessor`, `no_source_rows`, `grant_denied` (every matching row lacked a live producer grant), or `source_changed`. A slice or cut whose rows carried in part counts once, as `carried`. |
| `eshu_dp_aws_carry_forward_facts_total{failure_class, outcome}` | `carried`: rows handed to the new generation's commit; a `source_changed` on the same slice means they did not commit. `expired`: rows dropped because their slice outlived the bound, or a posture row, in a slice or a cut, did. `grant_denied`: matching rows the live grants rejected. |
| `eshu_dp_aws_carry_forward_age_seconds{failure_class, outcome}` | Histogram of row age, `outcome` `carried` or `expired`. A slice or cut observes its oldest carried row and, apart, its oldest expired row. An expired slice observes the row that expired it. Buckets 1h, 3h, 6h, 12h, 24h, 48h, 72h, 7d, 14d, 30d. A row observed after the host clock records 0, and a row with no `observed_at` is never observed; a log line with no age carries `age_unknown=true` instead of `carried_age_seconds`. |
| Span `collector.aws_carry_forward` | The predecessor reads and rebinding for one claim; `slice_count` counts slices and cuts, `posture_cut_count` the cuts. |
| Log `aws carry-forward slice decided` | Service, region, error class, `error_code`, outcome, source generation, carried count, oldest carried `observed_at`, and for carried and expired slices `carried_age_seconds` and `max_age_seconds` (`age_unknown=true` in place of `carried_age_seconds` when the oldest row has no `observed_at`); a sole-loader slice adds `sole_loader=true`; a slice with rows past the bound adds `expired_fact_count`. A posture cut logs the same record with `effect` `posture-truncated`, `expired_fact_count`, and `reemitted_fact_count` (rows the claim already held). |
| Log `aws carry-forward source changed before commit; refusing generation for retry` | Written by the storage verifier. |

## Known limits

- On non-sole-loader claims (`attributes.claim_regions` absent, malformed,
  mismatched, or multi-region), the Trusted Advisor kinds stay excluded
  (#12469 ruling K2), so no carried rows protect them: the finding reducer
  keeps prior TA rows on transient TA warnings (#12523) and
  `NonCarriedFailureObserver` accounts for the failure in the successor guard
  (#12590). On sole-loader claims (`attributes.claim_regions == [warning.region]`,
  #12482), `awscarry` carries `cloud_trusted_advisor_check` and
  `cloud_trusted_advisor_resource` rows across all regions (including `null`
  region) under the standard `MaxAge` bound and `Admit` grant check.
- The SSM host kinds are not carried (#12586), even on sole-loader claims. Graph truth survives a
  failed discovery call, but active-generation fact readers see no host rows
  for that generation. Measurement on an SSM-heavy fixture (8 SSM + 2 S3 prior
  vs 1 warning + 2 S3 successor) confirmed the raw half-prior `collector_ratio`
  check tripped (`3 * 2 < 10`) and refused the generation (#12590).
  `NonCarriedServices` and `NonCarriedFailureObserver` now expose the
  non-carried service classification (`ssm_host_inventory` regional,
  `trustedadvisor` account-global when not sole-loader) using the same
  `transientLoaderFailure`
  predicate as `DecideSlices`. When the raw `collector_ratio` check would
  refuse, the successor guard excludes only those failed slices' prior rows
  (and `aws_warning` rows on both sides) and still refuses warning-only
  successors, non-transient or unwarned shrinks, and any case where the
  surviving non-warning total falls under half of the adjusted prior.
- On multi-region claims (`len(claim_regions) > 1` or `claim_regions` absent),
  Security Hub cross-region aggregated findings whose payload `region` differs
  from `warning.region` still do not carry because another region's loader may
  have answered for them. On single-region sole-loader claims
  (`claim_regions == [warning.region]`, #12482), Security Hub carries every
  predecessor finding regardless of payload `region`.
- Only the claimed `Source` path carries. The `CommitClaimFacts` lane accepts
  only complete results with no warnings, so it never sees a transient
  `aws_warning`.
