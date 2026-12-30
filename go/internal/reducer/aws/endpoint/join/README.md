# internal/reducer/aws/endpoint/join

Owns the in-memory identity join from an AWS endpoint identity to the uid of a
materialized `CloudResource` node.

This package was carved out of the flat `internal/reducer` root.
It is a shared-core leaf, not a domain family: it registers no handler
and owns no domain, it just answers "which scanned node is this identity?".

## What it owns

| piece | file | what it does |
|---|---|---|
| `CloudResourceJoinIndex` | `cloud_resource_index.go` | four maps into one uid space: by ARN, by uid, by bare resource id, by correlation anchor |
| `BuildCloudResourceJoinIndex` | `cloud_resource_index.go` | folds a scope generation's `aws_resource` facts into the index |
| `CloudResourceUID` | `cloud_resource_index.go` | computes the stable node identity from account, region, type and id |
| `CloudResourceJoinIndex.ARNForUID` | `cloud_resource_index.go` | reverses a uid back to the ARN it was keyed on |
| `S3BucketJoinIndex` | `s3_bucket_index.go` | bucket-name to uid map shared by the three S3 slices |
| `BuildS3BucketJoinIndex` | `s3_bucket_index.go` | folds a scope generation's `aws_resource` S3 bucket facts into the index |
| `S3BucketNameFromARN`, `S3PostureBucketName` | `s3_bucket_index.go` | bucket-name derivation from S3 ARNs and posture structs |
| `SiblingTargetLoader`, `SiblingScopeLister`, `GlobalExposureTargetLoader`, `GlobalExposureTargetResult`, `CloudflareWAFLoader`, `CloudflareWAFRulesetResult`, `ParseAWSScopeID`, `SameAWSAccountRegionScope` | `sibling_targets.go` | cross-slice `(account_id, region)` sibling-scope target lookup, readiness poll, `aws-global` CloudFront/WAFv2 loader, and bounded truncation-aware active Cloudflare WAF loader contracts |
| `RelationshipTargetIndex`, `BuildEndpointTargetIndexes`, `CollectSiblingTargetKeys` | `sibling_target_index.go` | ambiguity-aware non-tombstone ARN/resource_id/anchor/ASG-InstanceIDs target index and sibling lookup-key extraction |
| `ECSTfstateLookup`, `ECSTfstateClaim`, `ECSTfstateResult` | `ecs_tfstate.go` | bounded lookup contract for active `terraform_state_resource` ECS service claims (including `ScopeID` and `RepoAmbiguous`) |

The index never fabricates a uid. Every entry comes from an `aws_resource` fact
that carried its own `account_id` and `region`, so a cross-account or
cross-region ARN resolves only if that account+region resource was scanned in
the same scope. That is the trust boundary: resolution is index membership, not
string construction.

`CloudResourceUID` takes the same inputs as the `aws_resource` fact's stable
key. That is what lets a relationship fact's resolved target recompute the
identical uid without a graph round trip.

## Why this is a shared leaf

The AWS relationship and security-group reachability slices at the reducer root
all resolve endpoints against this index, and so do the
`reducer/aws/iam/escalation` and `reducer/aws/iam/permissions` families. A family package may never import the reducer root,
so the index has to live below both. The S3 bucket-name index is shared the
same way by the logging and grant families and the still-in-root S3
internet-exposure slice. The root keeps `cloudResourceJoinIndex`,
`buildCloudResourceJoinIndex` and `cloudResourceUID` as an alias and two
forwarders in the cloudjoin stanza of `compat_cloud.go`, so its own callers compile
unchanged.

Because the type now lives here, the root cannot attach methods to it. The three
root-only lookups became free functions in `aws_relationship_join.go`
(`resolveCloudResourceSource`, `resolveCloudResourceTarget`) rather than moving,
since they return the root's `join_mode` metric vocabulary.

Imports point strictly downward. This package reaches `reducer/facts/decode`,
`reducer/facts/payload`, `reducer/facts/schema` and `internal/facts`, and it never
imports the parent `internal/reducer` package.

## Telemetry

This package registers no instrument and opens no connection.

A fact whose identity payload cannot be decoded is returned to the calling
handler as a quarantine value; the handler is what increments
`eshu_dp_reducer_input_invalid_facts_total`. That isolation is deliberate and
load-bearing: one malformed resource fact is skipped and dead-lettered
individually, so it never empties the join index for the whole scope, which
would stall every edge domain gating on the canonical-nodes-committed phase.

## Gotchas / invariants

- **Do not import the reducer root from here.** This is a leaf; reaching upward
  would recreate the cycle the package exists to break.
- **The maps are exported, so they are mutable by callers.** Two slices
  deliberately augment a built index with extra ARN keys (instance profiles,
  IAM role/user nodes). First writer wins there, and a caller that re-points an
  existing ARN silently changes another slice's resolution. Add, never
  overwrite.
- **`ARNForUID` reporting false is not the same as an empty ARN.** A resource
  identified only by a bare resource id is indexed without an ARN; callers that
  collapse the two lose that distinction.
- **`CloudResourceUID` is a durable identity.** It is recomputed independently
  by the edge projections, so changing its inputs orphans every node already
  written under the old uid.

## Related docs

- [Reducer package](../../../README.md)
- [Telemetry coverage](../../../../../../docs/internal/observability/telemetry-coverage.md)
