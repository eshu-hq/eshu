// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package internetexposure derives conservative internet-exposure state for
// EC2 instances, S3 buckets, and Phase 2 indirect public exposure paths
// (ALB, NLB, CloudFront, API Gateway, WAFv2/Cloudflare WAF, target group,
// ASG, and EC2 backend chains) projecting onto CloudResource graph nodes
// (issues #1301, #1232, and #12305).
//
// Two standalone domain handlers and one Phase 2 slice form the family:
//
//   - [EC2InternetExposureMaterializationHandler] (DomainEC2InternetExposure-
//     Materialization) projects ec2_instance_posture facts joined against ENI
//     relationship and security-group rule facts. A public IP alone never
//     means exposed: exposure requires an observed internet-ingress rule on a
//     security group attached (through an ENI) to the instance. Missing ENI,
//     SG, or rule evidence stays state=unknown, never a safe false, and raw
//     public IP addresses are never persisted.
//   - [S3InternetExposureMaterializationHandler] (DomainS3InternetExposure-
//     Materialization) projects s3_bucket_posture facts resolved through the
//     same scoped aws_resource S3 bucket join index LOGS_TO uses
//     ([cloudjoin.BuildS3BucketJoinIndex]). Posture whose source bucket did
//     not scan as an S3 CloudResource produces no row. Unknown or partial
//     posture stays state=unknown with a nil boolean, never a fabricated
//     false.
//   - Phase 2 indirect public exposure ([ExtractIndirectExposureRows],
//     [ExtractIndirectExposureFromMixed], [ExtractIndirectExposureWithCrossScope],
//     [CommitIndirectExposure]) runs inside DomainAWSRelationshipMaterialization
//     to emit (:CloudResource)-[:EXPOSED_VIA]->(:CloudResource) edges and disjoint
//     indirect_exposure_* CloudResource properties via [IndirectExposureWriter],
//     filtering unhealthy/draining/unused/unavailable ELB target-group targets,
//     supplementing ASG membership from InstanceIDs attributes, and joining
//     explicitly typed cross-scope loaders ([CrossScopeIndirectExposureInput])
//     for committed aws-global CloudFront/WAFv2 targets (default bound 2000) and
//     active Cloudflare WAF rulesets (default bounds 100 scopes / 2000 rulesets,
//     30s store TTL cache; classifying protected_l7 only on active enabled
//     rules with non-empty ManagedRulesetRefs or managed phase/kind rather than
//     custom/rate-limit or zero-enabled rulesets, and merging posture across
//     all CloudFront aliases and attached AWS WAFv2 ACLs; emitting
//     waf_posture=unknown rather than no_waf when truncated, and warning when
//     relevant resources are present without a configured loader), EC2 posture
//     gating, and graph-commit helpers for EC2 direct exposure, S3 exposure, and
//     Phase 2 indirect public exposure.
//
// Standalone handlers gate on the cloud_resource_uid / canonical_nodes_committed
// readiness phase before loading facts, retract prior-generation properties
// before writing, and never create CloudResource nodes: a missing uid is
// always a no-op. Phase 2 indirect exposure gates EC2 instance readiness only
// when live local EC2 resource or posture facts exist in the executing scope,
// emits not_exposed node rows only for local-scope backends so cross-slice
// internal load balancers never clobber sibling exposure, and
// CommitIndirectExposure runs generation-scoped write-then-retract on
// cross-generation commits (writing current edges/nodes before sweeping
// non-current generations) and scope-wide retract-before-write on retries,
// reopens/replays, or same-generation recommits (sameGenRefresh=true).
// Malformed facts are quarantined per-fact (input_invalid) while every valid
// fact in the same batch still projects. Rows are deduplicated by uid and
// sorted, so batched writes are deterministic across input permutations and
// idempotent across retries and reprojections.
//
// The exported surface includes
// [ExposureTier] (6-tier closed enum: PUBLIC-DIRECT+REACHABLE,
// PUBLIC-VIA-LB+REACHABLE, PUBLIC-VIA-LB, PUBLIC-IP-NOT-OPEN, PRIVATE,
// UNUSED_IN_RUNTIME), [ExposureTierRank], [HigherExposureTier],
// [NormalizeOpenInternetPorts], [ExposureAssessment], [EC2ExposureTierInput],
// [DeriveEC2ExposureTier], [LambdaTriggerKind], [LambdaTrigger],
// [LambdaExposureInput], [DeriveLambdaExposure],
// [EC2InternetExposureMaterializationDomainDefinition],
// [S3InternetExposureMaterializationDomainDefinition],
// [EC2InternetExposureMaterializationHandler],
// [S3InternetExposureMaterializationHandler], [EC2InternetExposureNodeWriter],
// [S3InternetExposureNodeWriter], [IndirectExposureWriter],
// [IndirectExposureInput], [CrossScopeIndirectExposureInput], [IndirectExposureResult],
// [ExtractEC2InternetExposureRows], [ExtractS3InternetExposureRows],
// [ExtractIndirectExposureRows], [ExtractIndirectExposureFromMixed],
// [ExtractIndirectExposureWithCrossScope], [HasLiveEC2InstancePosture],
// [CommitIndirectExposure],
// [EC2InternetExposureNodesNotReadyFailureClass], and
// [S3InternetExposureNodesNotReadyFailureClass]. Phase 2 indirect exposure
// projects only :CloudResource nodes and does not fabricate aws_ecr_image
// :CloudResource rows; cross-scope ECR :ContainerImage exposure derivation
// lives in internal/security/exposure (#12458). This package never imports
// internal/reducer.
//
// [GraphPostureExposureProjector] (a [PostureExposureProjector]) projects the
// canonical :CloudResource exposure_tier and open_internet_ports into the
// Postgres cloud_vulnerability_posture_current read model (#12549) through
// [PostureExposureStore] (cloudposture.PostureStore.ReconcileExposure). It
// reads the graph inside the store's per-(account_id, region) advisory lock, so
// concurrent projections land in read order and a stale read never overwrites a
// fresher one. A posture row resolves only when exactly one in-region
// :CloudResource matches its resource_id or ARN and carries an in-enum tier;
// unmatched, ambiguous, or out-of-enum resources project as unclassified (""),
// never PRIVATE, and a retracted graph tier clears the row back to "". The EC2
// direct handler runs it after its graph commit
// (EC2InternetExposureMaterializationHandler.PostureExposureProjector), and
// [CommitIndirectExposure] runs it after the Phase 2 commit when the writer is
// decorated with [WithPostureExposureProjection]. The security finding reducer
// runs the same projector after its posture write, which covers the other
// arrival order.
package internetexposure
