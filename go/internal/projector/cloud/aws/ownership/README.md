# AWS Cloud Resource Ownership Intent Builder

## Purpose

`projector/cloud/aws/ownership` builds the scope-generation reducer intent for
`DomainCloudResourceOwnershipCorrelation` (issue #12462).

## Trigger & Retract Safety

- **Trigger:** Presence of any `aws_resource` fact (`cloud.AWSResourceFactKind`)
  in the scope generation — never gated on ECR or Lambda presence alone,
  mirroring `projector/cloud/aws/image` (#5450). When a scope generation drops
  its last ECR repository or Lambda function, the intent still enqueues so the
  reducer retracts prior-generation `DERIVED_OWNED_BY` edges cleanly.
- **Acceptance unit:** `aws_resource_materialization:<scope_id>`, sharing the
  `cloud_resource_uid` `canonical_nodes_committed` readiness gate published by
  `DomainAWSResourceMaterialization`.
