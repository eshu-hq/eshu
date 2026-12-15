# Cloud Security Finding, Vulnerability Posture, and Trusted Advisor Payloads (schema version 1)

This package holds the schema-version-1 typed payload structs for the
provider-neutral security finding, resource vulnerability posture, and Trusted
Advisor fact kinds (`eshu-hq/eshu-sdk#118`, `eshu-hq/eshu#12404`,
`eshu-hq/eshu-sdk#123`, `eshu-hq/eshu#12453`, `eshu-hq/eshu-sdk#133`).
Collectors and reducer/query consumers meet here through `factschema.Decode*` and `factschema.Encode*`.

- Go import path: `github.com/eshu-hq/eshu-sdk/factschema/securityfinding/v1`
- Module: `github.com/eshu-hq/eshu-sdk/factschema` (no `go/internal` imports)

## Fact kinds

| Fact kind | Struct | Decode function | Schema version |
| --- | --- | --- | --- |
| `cloud_security_finding` | `CloudSecurityFinding` | `factschema.DecodeCloudSecurityFinding` | `1.0.0` |
| `cloud_resource_vulnerability_posture` | `CloudResourceVulnerabilityPosture` | `factschema.DecodeCloudResourceVulnerabilityPosture` | `1.0.0` |
| `cloud_trusted_advisor_check` | `CloudTrustedAdvisorCheck` | `factschema.DecodeCloudTrustedAdvisorCheck` | `1.0.0` |
| `cloud_trusted_advisor_resource` | `CloudTrustedAdvisorResource` | `factschema.DecodeCloudTrustedAdvisorResource` | `1.0.0` |

## Required vs. optional fields and strict decode validation

Field presence follows Contract System v1 §3.1: non-pointer fields without
`omitempty` are schema-required, while optional fields are pointers, slices, or
maps with `omitempty` so absent stays distinct from observed zero or `false`.

All four kinds are strict v1 contracts with no legacy pre-typing raw-map
consumers. Their `factschema.Decode*` seams enforce strict validation on top of
presence checks and return a classified `input_invalid` `*DecodeError` on any
violation:

### `cloud_security_finding`

- **Required non-empty strings**: `provider`, `source_service`, `account_id`,
  `region`, `finding_id`, `dedup_key`, `finding_type`, `severity_label`, and
  `record_state`.
- **Closed enums**:
  - `severity_label` (required): `CRITICAL`, `HIGH`, `MEDIUM`, `LOW`,
    `INFORMATIONAL`
  - `record_state` (required): `ACTIVE`, `ARCHIVED`
  - `category` (optional): `threat`, `posture`, `vulnerability`, `health`
  - `workflow_status` (optional): `NEW`, `NOTIFIED`, `SUPPRESSED`, `RESOLVED`
- **Bounded numerics (when present)**:
  - `severity_score`: finite `float64` in `[0, 100]`
  - `epss_score`: finite `float64` in `[0, 1]`
  - `event_count`, `archived_count`: `int64 >= 0`
- **Additive optional enrichment fields**: `fix_available`, `exploit_available`,
  `epss_score`, `cve_id`, `package_name`, `installed_version`, `fixed_version`,
  `remediation_action`, `archived_count`, plus container image fields on
  `AffectedResource` (`platform`, `image_digest`, `image_tags`,
  `repository_name`).
- **Additive optional actor session identity** (`eshu-hq/eshu-sdk#133`), on
  `ActorSummary`: `principal_id` (raw provider principal ID such as
  `AROA...:alice@example.com` or `AIDA...`), `role_session_name` (session name
  parsed from AssumedRole, SSO, or federated sessions), and `user_name`
  (provider user or role display name, for example GuardDuty
  `AccessKeyDetails.UserName`). All three are `*string` with `omitempty`.
- **Additive optional sample flag** (`eshu-hq/eshu-sdk#133`): `is_sample`
  (`*bool`, `omitempty`) is `true` for provider-generated synthetic findings
  (for example GuardDuty `CreateSampleFindings`), `false` when the source
  explicitly reported a real finding, and absent (`nil`) when the source did not
  report it. Consumers must not treat absent as `false`.
- **Timestamps (when present)**: `first_seen_at`, `last_seen_at`
  (`time.RFC3339Nano`).

### `cloud_resource_vulnerability_posture`

- **Required non-empty strings**: `provider`, `source_service`, `account_id`,
  `region`, `resource_type`, `resource_id`, `scan_status`.
- **Closed enum**:
  - `scan_status` (required): `ACTIVE`, `INACTIVE`, `UNSUPPORTED`, `SUSPENDED`,
    `TRUNCATED`, `UNKNOWN`
- **Required non-negative `int64` counts**: `critical_count`, `high_count`,
  `medium_count`, `low_count`, `informational_count`, `total_findings_count`,
  `public_exploit_count`, `critical_with_exploit_and_fix_count`,
  `fix_os_update`, `fix_kernel_reboot`, `fix_app_dep`, `no_fix_yet`.
- **Timestamps (when present)**: `last_scanned_at`, `observed_at`
  (`time.RFC3339Nano`).

### `cloud_trusted_advisor_check`

- **Required non-empty strings**: `provider`, `account_id`, `check_id`,
  `dedup_key`, `name`, `status`, `source`.
- **Closed enums**:
  - `status` (required): `ERROR`, `WARNING`, `OK`
  - `source` (required): `ta_check`, `security_hub`, `rds`, `well_architected`,
    `compute_optimizer`, `cost_optimization_hub`, `other`
- **Required non-negative `int64` counts**: `error_count`, `warning_count`,
  `ok_count`, `suppressed_count`.
- **Timestamp (when present)**: `last_updated_at` (`time.RFC3339Nano`).

### `cloud_trusted_advisor_resource`

- **Required non-empty strings**: `provider`, `account_id`, `check_id`,
  `resource_id`, `dedup_key`, `status`.
- **Closed enums**:
  - `status` (required): `ERROR`, `WARNING`, `OK`
  - `source` (optional): `ta_check`, `security_hub`, `rds`, `well_architected`,
    `compute_optimizer`, `cost_optimization_hub`, `other`
- **Timestamp (when present)**: `last_updated_at` (`time.RFC3339Nano`).

## Privacy and sanitization boundaries

- `ActorSummary` carries sanitized identity and network metadata only. Never
  add secret keys, session tokens, credentials, or raw request/response
  payloads.
- `ActionSummary` carries sanitized operation and network attributes only.
- `CloudTrustedAdvisorResource.Metadata` (`map[string]string`) must carry
  sanitized advisor metadata only — never secrets, credentials, or PII.
- Top-level schemas are open (`additionalProperties: true`) with no
  polymorphic `Attributes` pass-through.

## Regeneration

After changing any struct in this package, regenerate the canonical schemas,
refresh the `fixturepack/schema/` copies, keep `fixturepack/payloads/` aligned,
and run the module tests:

```bash
cd factschema
GOWORK=off go generate ./...
cp schema/cloud_security_finding.v1.schema.json fixturepack/schema/
cp schema/cloud_resource_vulnerability_posture.v1.schema.json fixturepack/schema/
cp schema/cloud_trusted_advisor_check.v1.schema.json fixturepack/schema/
cp schema/cloud_trusted_advisor_resource.v1.schema.json fixturepack/schema/
GOWORK=off go test ./... -count=1
```

## Telemetry

None. This package has no runtime, network, queue, graph, or telemetry path.
