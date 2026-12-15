# AWS Fact Payloads (schema version 1)

This package holds the schema-version-1 typed payload structs for the `aws`
fact family. A reducer handler never reads `Envelope.Payload["some_key"]` for
these kinds directly; it decodes through the parent `factschema` package's
kind-keyed seam (for example `factschema.DecodeAWSResource`) and receives one
of these structs, validated.

- Go import path: `github.com/eshu-hq/eshu/sdk/go/factschema/aws/v1`
- Module: `github.com/eshu-hq/eshu/sdk/go/factschema` (no `go/internal` imports)

## Purpose

Fourteen AWS-backed fact kinds decode through this package:

| Fact kind | Struct | Decode function |
| --- | --- | --- |
| `aws_resource` | `Resource` | `factschema.DecodeAWSResource` |
| `aws_relationship` | `Relationship` | `factschema.DecodeAWSRelationship` |
| `aws_dns_record` | `DNSRecord` | `factschema.DecodeAWSDNSRecord` |
| `aws_image_reference` | `ImageReference` | `factschema.DecodeAWSImageReference` |
| `aws_security_group_rule` | `SecurityGroupRule` | `factschema.DecodeAWSSecurityGroupRule` |
| `aws_warning` | `Warning` | `factschema.DecodeAWSWarning` |
| `aws_service_attempt` | `ServiceAttempt` | `factschema.DecodeAWSServiceAttempt` |
| `aws_cloudtrail_activity_summary` | `CloudTrailActivitySummary` | `factschema.DecodeAWSCloudTrailActivitySummary` |
| `ec2_instance_posture` | `EC2InstancePosture` | `factschema.DecodeEC2InstancePosture` |
| `rds_instance_posture` | `RDSInstancePosture` | `factschema.DecodeRDSInstancePosture` |
| `s3_bucket_posture` | `S3BucketPosture` | `factschema.DecodeS3BucketPosture` |
| `s3_external_principal_grant` | `S3ExternalPrincipalGrant` | `factschema.DecodeS3ExternalPrincipalGrant` |
| `aws_ssm_host_application` | `SSMHostApplication` | `factschema.DecodeSSMHostApplication` |
| `aws_ssm_host_platform` | `SSMHostPlatform` | `factschema.DecodeSSMHostPlatform` |

## Ownership boundary

This package owns the Go type definitions and JSON codec for these fact
kinds' payloads. It does not own decode dispatch, schema-version routing, or
required-field validation — that lives in the parent `factschema` package
(`decode.go`, `decode_aws.go`, `decode_aws_attempt.go`,
`decode_aws_cloudtrail.go`). It does not own graph
projection; reducer handlers under `go/internal/reducer` consume the decoded
structs but live outside this module.

## Exported surface

`Resource`, `Relationship`, `DNSRecord`, `ImageReference`,
`SecurityGroupRule`, `Warning`, `ServiceAttempt` (with its `AttemptOutcome*`
constants), `CloudTrailActivitySummary`, `CloudTrailActivityEvent` (with
`CloudTrailAnchorKind*` and `CloudTrailActivityMax*` constants),
`EC2InstancePosture`, `RDSInstancePosture`,
`S3BucketPosture`, `S3ExternalPrincipalGrant`, `SSMHostApplication`,
`SSMHostPlatform`, and their nested helper structs; canonical `ResourceType*`
constants in `resource_types.go` (including the 17 attack-surface resource
types such as `ResourceTypeAutoScalingGroup`, `ResourceTypeEC2LaunchTemplate`,
`ResourceTypeWAFv2WebACL`, `ResourceTypeOpenSearchDomain`,
`ResourceTypeVPCFlowLog`, `ResourceTypeVPCEndpoint`,
`ResourceTypeVPCPeeringConnection`, `ResourceTypeEC2TransitGateway`,
`ResourceTypeEC2TransitGatewayAttachment`, `ResourceTypeVPCRouteTable`,
`ResourceTypeCloudTrailTrail`, `ResourceTypeGuardDutyDetector`,
`ResourceTypeELBv2*`, and `ResourceTypeRoute53HostedZone`); canonical
`WarningKind*` and `ErrorClass*` vocabulary constants for `aws_warning` in
`warning_codes.go`; and typed nested attribute shapes + `Decode*` accessors
across `attribute_shapes*.go` (active reducer-consumed shapes in
`attribute_shapes.go`, `attribute_shapes_relationship.go`, and
`attribute_shapes_running_image.go`; staged attack-surface shapes in
`attribute_shapes_attack_surface.go` and
`attribute_shapes_attack_surface_security.go`).
See each symbol's godoc comment for its full field list; the required/optional
split below is the contract most callers need first.

## Dependencies

Standalone within `github.com/eshu-hq/eshu/sdk/go/factschema`: non-test files
in this package import only Go standard library packages (`encoding/json`,
`fmt`, `math`, `strings`, `time`) plus the module-internal
`sdk/go/factschema/internal/jsonnum` helper. It carries no dependency on
`go/internal/...` — see the module `README.md` for the rule.

## Required vs. optional fields, per struct

Field mutability encodes the contract, per Contract System v1 §3.1
(`docs/internal/design/contract-system-v1.md`):

- **Required**: a non-pointer field with no `omitempty` tag. The decode seam
  rejects a payload that omits a required field, or supplies an explicit JSON
  null for one, with a classified `input_invalid` error naming the field,
  never a zero-value struct. A present-but-empty value (for example the empty
  string) is a valid observed value and decodes normally.
- **Optional**: a pointer field, or a slice/map carrying `omitempty`. An
  absent optional field decodes to nil, not a defaulted zero value.

| Struct | Required identity fields | Why |
| --- | --- | --- |
| `Resource` | `AccountID`, `ResourceID`, `Region`, `ResourceType` | The collector emitter (`awscloud.NewResourceEnvelope`) validates all four non-empty. Missing any one previously produced an empty-string graph uid; the decode seam now dead-letters it as `input_invalid` instead. |
| `Relationship` | `AccountID`, `Region`, `RelationshipType`, `SourceResourceID`, `TargetResourceID` | The collector emitter (`awscloud.NewRelationshipEnvelope`) validates all five non-empty (`source_resource_id` defaults to `source_arn`, `target_resource_id` to `target_arn`, so one identity is always present). |
| `DNSRecord` | `AccountID`, `Region`, `HostedZoneID`, `RecordName`, `NormalizedRecordName`, `RecordType` | Route 53 records are keyed by zone, normalized name, and type; optional values, alias target, and routing policy describe the record body without changing the identity. |
| `ImageReference` | `AccountID`, `Region`, `RepositoryName`, `ImageDigest`, `ManifestDigest` | ECR image identity requires the repository plus digest pair; tags and media types are optional observations. |
| `SecurityGroupRule` | `AccountID`, `Region`, `GroupID`, `Direction`, `IPProtocol`, `SourceKind`, `SourceValue` | The collector emitter (`awscloud.NewSecurityGroupRuleEnvelope`) validates `group_id` non-empty and always emits the rest from a boundary and a normalized `(kind, value)` pair. `GroupID` anchors the `SecurityGroup` node the reachability edge hangs off. |
| `Warning` | `AccountID`, `Region`, `WarningKind` | Warnings remain scoped to an account/region boundary and a bounded warning category; messages and attributes are optional evidence. |
| `EC2InstancePosture` | `AccountID`, `Region` | The emitter validates `instance_id` OR `arn` non-empty as an either-or identity, so neither `InstanceID` nor `ARN` can be required on its own — requiring one would dead-letter a valid fact identified only by the other. |
| `RDSInstancePosture` | `AccountID`, `Region`, `PubliclyAccessible`, `StorageEncrypted`, `IAMDatabaseAuthenticationEnabled`, `MultiAZ`, `DeletionProtection`, `BackupRetentionPeriod`, `PerformanceInsightsEnabled`, `PerformanceInsightsRetentionDays` | RDS posture facts always emit these observed security flags and retention values, while resource identity and engine details remain optional. |
| `S3BucketPosture` | `AccountID`, `Region` | Same either-or shape: the emitter validates `bucket_arn` OR `bucket_name` non-empty, so neither `BucketARN` nor `BucketName` is required on its own. |
| `S3ExternalPrincipalGrant` | `AccountID`, `Region`, `PrincipalKind`, `PrincipalValue`, `GrantOutcome`, `IsPublic`, `IsCrossAccount`, `IsServicePrincipal`, `IsUnsupported` | Grant facts classify one normalized policy principal and outcome without carrying raw policy JSON. |
| `SSMHostApplication` | `Partition`, `AccountID`, `Region`, `InstanceID`, `ResourceType`, `SourceType`, `SchemaVersion`, `CaptureTime` | One allowlisted `AWS:Application` row for one EC2 managed node in one dated capture; the six row fields (`Name`, `Version`, `Release`, `Epoch`, `PackageID`, `Architecture`) are optional-when-present. A missing or invalid `CaptureTime` emits no fact. |
| `SSMHostPlatform` | `Partition`, `AccountID`, `Region`, `InstanceID`, `ResourceType`, `SourceType`, `ObservationTime` | The platform observation for one EC2 managed node; `CaptureTime` is set only for inventory-sourced evidence, never invented for `DescribeInstanceInformation` reads. |

Missing a required identity field dead-letters as `input_invalid` rather than
forming an empty-string graph identity — this is the accuracy fix this
package exists to add.

`Resource.Tags` is a pointer to a map, not a plain map, so the two "empty"
states stay distinct across a round trip: a nil pointer means the collector
did not observe tags (omitted from the payload), while a non-nil pointer to
an empty map means the collector observed the resource and found zero tags
(marshals as `"tags":{}` and round-trips back to a non-nil empty map). A
plain map with `omitempty` could not express "observed empty" — an empty map
would be omitted and decode back as nil. The same either-or-nil pattern
applies to every `*bool` posture field on `EC2InstancePosture` and
`S3BucketPosture`: nil means unreported, `false` means an observed negative.

## The Attributes pass-through boundary

`Resource` and `Relationship` are **polymorphic generic envelopes**: one fact
kind carries every AWS resource type (S3 buckets, IAM roles, EC2 instances,
RDS instances, ...) or every relationship verb. A single typed struct cannot
fully type either without the optional-everything anti-pattern (design §3.3
rejects it) or a per-resource-type redesign (out of scope for this issue).

Both structs instead type and validate the shared identity contract and the
common fields more than one consumer reads, and pass every remaining,
service- or verb-specific payload key through untyped in `Attributes
map[string]any`, with JSON type fidelity preserved by a custom
`UnmarshalJSON`/`MarshalJSON` pair.

**The pass-through is nested, not flat.** The collector emitter does not
write service-specific fields as top-level payload keys; it nests them one
level deep under a single `"attributes"` object
(`payload["attributes"] = {"engine": ..., "role_arns": ...}`). So a
service-specific field lands at `Attributes["attributes"][key]`, not
`Attributes[key]` directly.

**A bounded subset of that nested pass-through is typed** across two distinct
catalogs:

- **Currently read by core reducers** (`attribute_shapes.go`,
  `attribute_shapes_relationship.go`, and `attribute_shapes_running_image.go`;
  issues #4631 and #5450): resource_type/relationship_type-keyed shapes (EC2
  volume `encrypted`/`attachments`, KMS key `key_manager`, IAM instance-profile
  `role_arns`, EC2 instance `ami_id`, ECS task `containers`, Lambda function
  `image_uri`/`resolved_image_uri`, CloudWatch alarm `dimensions`, X-Ray
  sampling-rule `service_name`, and `lambda_function_uses_image`
  `package_type`/`resolved_image_uri`), plus the two resource-type-agnostic
  workload/service-anchor shapes (`ResourceAnchorAttributes` for the top-level
  `workload_id`/`workload_ids`/`service_name`/`service_names`/`environment`
  tags, `ResourceNestedAnchorAttributes` for the nested `service_name`/
  `service_names` a small allow-listed set of resource types publish).
- **Staged contract-first for Epic `eshu-hq/eshu#12317`**
  (`attribute_shapes_attack_surface.go` and
  `attribute_shapes_attack_surface_security.go`): 10 attack-surface shapes
  (`DecodeResourceEC2LaunchTemplateAttributes`,
  `DecodeResourceELBv2LoadBalancerAttributes`,
  `DecodeRelationshipELBv2TargetGroupTargetsInstanceAttributes`,
  `DecodeResourceAutoScalingGroupAttributes`,
  `DecodeResourceRoute53HostedZoneAttributes`,
  `DecodeResourceWAFv2WebACLAttributes`,
  `DecodeResourceOpenSearchDomainAttributes`,
  `DecodeResourceVPCFlowLogAttributes`,
  `DecodeResourceCloudTrailTrailAttributes`, and
  `DecodeResourceGuardDutyDetectorAttributes`). No core reducer reads these 10
  shapes yet; they are staged ahead of `#12304` (live `eshu-collector-aws-cloud`
  loaders) and `#12305` (core reducers), whose Wave 1 PRs import this
  `eshu-sdk/factschema` revision sequentially.

Each shape has a validating `Decode<Resource|Relationship><Shape>` accessor; a
consumer calls that instead of reading `Attributes["attributes"][key]` (or,
for the anchor shapes, `Attributes[key]`) directly, and MUST route a non-nil
error — a present-but-wrong-JSON-typed value — through the same
`input_invalid` dead-letter path a missing required identity field already
uses, never substitute a silently coerced or zero value.

**Everything else stays untyped.** This is a deliberately bounded catalog, not
a general per-resource-type schema — the remaining ~470+ AWS resource types
and their service-specific fields are still read (if a consumer needs one)
through the reducer's own local map lookup on
`Attributes["attributes"]`/`Attributes`, honestly not yet a typed contract.
**Escape hatch:** when a new consumer needs a field this file does not yet
type, add a typed accessor here following the same pattern, or — if the field
represents a wholly new kind of fact rather than a refinement of an existing
`aws_resource`/`aws_relationship` envelope — mint a dedicated fact kind
instead. Typing the remaining, not-yet-consumed service-specific fields ahead
of a real consumer is deferred as a distinct, larger increment (design §7,
remaining families, epic #4566). It is not a gap in this package's
identity-accuracy goal, which is complete and uniform across every
`aws_resource` and `aws_relationship` consumer today.

The non-polymorphic structs are each scoped to one fact kind with a known field
set, so none of them carries an `Attributes` pass-through.

## Changing a struct

Any field change here is a payload-schema change.

- **Additive optional field** (new pointer/`omitempty` field): a minor schema
  bump. Add the field, regenerate, and commit the schema in the same change.
- **Remove, rename, or narrow a field**: a major schema bump. It needs a
  conversion shim in the parent package's decode seam (`decode.go`,
  `decodeLatestMajor`) — see the module `README.md` — never a silent edit
  here.

Regenerate after any struct change:

```bash
cd sdk/go/factschema
go generate ./...
```

`schema_gen_test.go`'s `TestSchemasHaveNoDrift` fails the build on drift. The
decode seam derives its required-field set reflectively from each struct's
tags (`../../fields.go`), so there is no separate map to update;
`TestDerivedKeySetsMatchGeneratedSchemas` fails if that reflective set ever
diverges from the generated schema, and `TestPayloadStructShapeConvention`
rejects a field shape that would make "required" ambiguous (a pointer without
`omitempty`, or a non-pointer scalar with it — slice/map fields are exempt
from the second rule since a nil slice/map is already indistinguishable from
an absent key). Removing a struct field without updating
`resourceKnownKeys` / `relationshipKnownKeys` (for `Resource` /
`Relationship`) would silently leak that field into `Attributes` instead of
failing loudly — keep the known-keys set and the struct's field tags in
lockstep. Removing, renaming, or narrowing a field is a major schema bump and
needs a conversion shim in the parent package's decode seam — see the module
`README.md`.

## Telemetry

None. This package has no runtime, network, queue, graph, or telemetry
emission path — see the module `README.md`'s no-observability-change note.

## Gotchas / invariants

- Attributes nesting: reach a TYPED service-specific field through its
  `Decode<Resource|Relationship><Shape>` accessor in `attribute_shapes*.go`
  (issues #4631, #5450, and staged attack-surface shapes for #12317); reach an
  UNTYPED one through the reducer's own
  `payloadAttributes(resource.Attributes)["key"]` map lookup, never
  `Attributes["key"]` directly — see "The Attributes pass-through boundary"
  above.
- A named field always wins over a same-named `Attributes` key on
  `MarshalJSON`; `resourceKnownKeys` / `relationshipKnownKeys` entries are
  stripped from `Attributes` before merging back to a flat payload.
- The reducer decodes only the latest struct per fact kind. Older-schema-major
  shims live in the parent package's `decodeLatestMajor`, never here.

## Related docs

- `docs/internal/design/contract-system-v1.md` — §3.1 module layout, §3.2
  decode seam, §5 versioning, §7 migration plan.
- `docs/internal/contract-system-contributor-summary.md`
- Parent module `README.md` (`sdk/go/factschema/README.md`) — decode seam,
  classified errors, schema generation.
