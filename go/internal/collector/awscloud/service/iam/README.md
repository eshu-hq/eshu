# AWS IAM Scanner

## Purpose

`internal/collector/awscloud/service/iam` owns the IAM scanner contract for the
AWS cloud collector. It converts roles, users, managed policies, instance
profiles, trust principals, and IAM relationships into `awscloud` observations.
It also emits derived `aws_iam_permission` facts and `secrets_iam_posture`
source facts: normalized, metadata-only projections of inline, attached
managed, and role trust policy statements. When the account has an IAM account
alias, it also emits one `aws_account` resource named by the alias.

## Ownership boundary

This package owns scanner-level IAM fact selection and IAM relationship
mapping. It does not own AWS SDK pagination, STS credentials, workflow claims,
fact persistence, graph writes, or reducer admission.

```mermaid
flowchart LR
  A["IAM API adapter"] --> B["Client"]
  B --> C["Scanner.Scan"]
  C --> D["awscloud.ResourceObservation"]
  C --> E["awscloud.RelationshipObservation"]
  C --> G["awscloud.IAMPermissionObservation"]
  C --> H["secretsiam source observations"]
  D --> F["facts.Envelope"]
  E --> F
  G --> F
  H --> F
```

## Exported surface

See `doc.go` for the godoc contract.

- `Client` - minimal IAM read surface consumed by `Scanner`, including
  `ListAccountAliases`.
- `Scanner` - emits IAM resource, relationship, and derived permission fact
  envelopes for one boundary.
- `Role` - scanner-owned IAM role representation, including its normalized
  permission statements.
- `User` - scanner-owned IAM user principal, including its normalized permission
  statements.
- `Policy` - scanner-owned IAM managed policy representation.
- `InstanceProfile` - scanner-owned IAM instance profile representation.
- `OIDCProvider` - scanner-owned IAM OIDC provider representation with URL
  fingerprint and counts only.
- `CoverageWarning` - explicit source-local warning state emitted as
  `secrets_iam_coverage_warning`.
- `TrustPrincipal` - normalized principal from a role trust policy.
- `PolicyStatement` - normalized, metadata-only IAM policy statement (effect,
  action set, resource pattern, condition key/operator summary; no raw JSON or
  values).
  `Source` distinguishes inline, attached managed, trust, and
  permissions-boundary policy documents.

## Dependencies

- `internal/collector/awscloud` for boundaries, resource and relationship
  constants, and envelope builders.
- `internal/collector/secretsiam` for secrets/IAM posture source fact
  envelopes.
- `internal/facts` for the emitted fact envelope type.

The package depends on a small `Client` interface rather than the AWS SDK for Go
v2 so tests can use fake clients and runtime adapters can own SDK behavior.

## Telemetry

This scanner emits no metrics, spans, or logs directly. The runtime adapter that
implements `Client` must record IAM API call counts, throttles, page latency,
scan duration, and warnings/failures.

## Gotchas / invariants

- IAM is global, but scans still carry the claim region from the AWS collector
  boundary so the scheduler can partition work consistently.
- Role trust principals become relationships to principal identities; they do
  not create canonical principal graph truth in this package.
- Inline policy names remain role attributes. Managed policies become resources
  and role-to-policy relationships.
- The scanner stops on client errors, wrapping them with `%w` so retry and
  dead-letter classification still sees the typed AWS error. Runtime adapters
  decide whether an AWS service error is retryable, terminal, or a warning fact.
  The one exception is `ListAccountAliases` (below).
- Account alias: the first non-blank alias from `ListAccountAliases` becomes an
  `aws_account` resource (`resource_type: aws_account`, `name` and
  `attributes.account_alias` set to the alias). Its ARN and `resource_id` are
  the account root ARN `arn:<partition>:iam::<account_id>:root`. The partition
  comes from the first role, user, policy, instance profile, or OIDC provider
  ARN seen in the scan, falling back to the boundary region, so GovCloud and
  China accounts match their real nodes even though the IAM boundary region is
  global. The reducer materializes it as a `CloudResource`, and the security
  account-name hydration query reads `name` from it. An empty or whitespace-only
  alias list, or a blank boundary account ID, emits nothing and no warning.
- `ListAccountAliases` access denied (`AccessDenied` or `AccessDeniedException`
  in the unwrapped `smithy.APIError`) does not fail the scan. The scanner emits
  one `aws_warning` (`warning_kind: iam_account_alias_access_denied`,
  `error_class: access_denied`) and keeps every other IAM fact. Any other error
  from that call fails the scan like the other list calls.
- Trust policy JSON is transient parse input only. Do not persist it in facts,
  metric labels, logs, status errors, or graph properties.
- Derived `aws_iam_permission` facts are metadata-only. The scanner emits only
  the normalized statement (effect, action set, resource pattern, condition key
  and operator names, and trust assume-principals). It never persists the raw
  policy JSON body or condition values, which can embed source IPs, tags, or
  other sensitive selectors. The SDK adapter normalizes documents at the wiring
  boundary so this package never holds raw policy JSON.
- `secrets_iam_posture` facts use their own `collector_kind` and remain source
  facts only; reducers own trust-chain, posture, and graph promotion decisions.
- Per-principal managed policy document fan-out is bounded in the SDK adapter to
  avoid an N+1 against IAM (each managed document costs a GetPolicy +
  GetPolicyVersion pair). The scanner consumes already-normalized statements.
- These facts are emitted but not yet consumed. The reducer graph projection
  (CAN_ASSUME / escalation-primitive edges) is a separate principal-review PR
  under issue #1134.

## Related docs

- `docs/public/services/collector-aws-cloud.md`
- `docs/public/guides/collector-authoring.md`
