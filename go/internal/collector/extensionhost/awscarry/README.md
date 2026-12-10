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

## Which rows carry

`kinds.go` maps every kind `collector-aws-cloud` produces to the payload
field that names its service: `service_kind` for the `aws_*` and posture
kinds, and `source_service` for `cloud_security_finding` and
`cloud_resource_vulnerability_posture`. A row carries only when that field
equals the failed service and its `region` is the warning's region or
`aws-global`. `kinds_pin_test.go` walks the fact-kind registry, so a new AWS
kind fails the test until someone classifies it.

Excluded kinds, with the reason recorded in `kinds.go`:

- `aws_warning`: the warning describes the current claim, so it is never
  carried.
- `aws_relationship`, `aws_ssm_host_application`, `aws_ssm_host_platform`: the
  pinned schema declares no service field, so a row cannot be matched to a
  service without a raw payload guess.
- `aws_tag_observation`: no pinned schema.
- `cloud_trusted_advisor_check`, `cloud_trusted_advisor_resource`: Trusted
  Advisor is account-global. Its payload has no loader service field
  (`aws_service` names the service a check is about, not the
  `trustedadvisor` loader), and `region` is optional and nullable. A row can
  be tied neither to the failed loader nor to the warning's region or
  `aws-global`, so a throttled Trusted Advisor loader still retracts its rows.

A carried kind's schema must declare its service field and require a non-null
`region`. `TestCarryableKindsDeclareServiceKeyAndRegion` fails for any carried
kind whose region is missing, optional, or nullable. The `aws_*` schemas keep
`service_kind` optional; a row without it never matches a slice and is not
carried.

## Identity and verification

A carried row keeps payload, stable key, schema version, source reference,
`observed_at`, and tombstone flag. It takes a new fact id from
`factenvelope.InternalFromSDKFact` with the new generation, the same formula
the host uses for its own facts. A row whose `(kind, stable key)` the claim
already emitted is skipped. The caller's `Admit` function applies the live
producer grants, so a revoked kind is not carried.

The source is the scope's newest pending or active generation other than the
claim's own. A carried row from a generation that itself carried is carried
again, so a service that stays throttled keeps its facts across several
generations, and `observed_at` shows how old they are. The verification
writer re-checks the source inside the commit transaction, under the scope
row lock. If the source moved, it returns `*SourceChangedError`, which is
retryable, and the whole generation rolls back. It also records one marker
per slice under `aws_carry_forward` in the new generation's payload.

Carry never sets `TrustedDeletion`, and it does not change supersession or
the reducer. The successor guard counts own and carried rows together,
because they arrive in the same stream.

## Telemetry

| Signal | What it shows |
| --- | --- |
| `eshu_dp_aws_carry_forward_slices_total{failure_class, outcome}` | One per decided slice: `carried`, `no_predecessor`, `no_source_rows`, or `source_changed`. |
| `eshu_dp_aws_carry_forward_facts_total{failure_class, outcome}` | Rows handed to the commit for carried slices. A refused commit rolls them back. |
| Span `collector.aws_carry_forward` | The predecessor read and rebinding for one claim. |
| Log `aws carry-forward slice decided` | Service, region, error class, outcome, source generation, carried count, oldest carried `observed_at`. |
| Log `aws carry-forward source changed before commit; refusing generation for retry` | Written by the storage verifier. |

## Known limits

- The kinds without a schema-declared service field are not carried, so a
  throttled service can still lose its `aws_relationship` and SSM host rows,
  and a throttled Trusted Advisor loader loses its check and resource rows.
  Carrying them needs a factschema minor bump that adds a loader service
  field and, for Trusted Advisor, a required region.
- Only the claimed `Source` path carries. The `CommitClaimFacts` lane accepts
  only complete results with no warnings, so it never sees a transient
  `aws_warning`.
