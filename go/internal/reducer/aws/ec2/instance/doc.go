// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package instance materializes EC2 instances as canonical CloudResource
// graph nodes and augments them with identity properties (issue #1146 PR-A,
// issue #5448).
//
// The EC2 scanner deliberately does not emit an aws_resource inventory fact
// for instances (instances are high-cardinality and ephemeral), so the node
// domain ([EC2InstanceNodeMaterializationHandler]) is the only path that
// materializes an EC2 instance as a graph node: it projects
// ec2_instance_posture facts into deterministic node rows keyed by the
// canonical cloud_resource_uid and, after the write succeeds (or is a
// legitimate no-op for an empty generation), publishes the
// cloud_resource_uid / canonical_nodes_committed readiness phase under its
// own distinct entity key. The identity domain
// ([EC2InstanceIdentityMaterializationHandler]) gates on that exact phase and
// SETs only the disjoint ami_id, display_name, launch_template_id, and
// autoscaling_group_name properties (retract-first per
// scope_id+evidence_source) onto the already-created node — never the base
// identity/posture fields the node domain owns, so the dual-domain write is
// safe to MERGE onto the same uid.
//
// Both handlers never fabricate graph state: a posture fact that carries
// neither an instance id nor an arn, a tombstoned instance, and (identity
// only) an instance where all four identity augment properties are unobserved
// produce no row. A malformed fact
// is quarantined per-fact (input_invalid) while every valid fact in the same
// batch still projects. Rows are deduplicated by uid under the #5007
// max-source_order_key rule and sorted, so a batched write is byte-stable
// and idempotent across retries and reprojections.
//
// The identity domain's constant, DomainEC2InstanceIdentityMaterialization
// (carried over from the reducer root's ec2_identity_domains.go note),
// is AUGMENT-ONLY on the existing cloud_resource_uid keyspace: it
// projects the #5448 aws_ec2_instance aws_resource fact's ami_id (and
// the disjoint ec2_identity_* properties) onto the node owned by
// DomainEC2InstanceNodeMaterialization (#1146 PR-A) and never creates a
// node. That node domain publishes its canonical_nodes_committed phase
// under the distinct entity key
// "ec2_instance_node_materialization:<scope>", and the identity domain
// gates on that exact single key -- mirroring
// DomainRDSPostureMaterialization's single-key gate on
// DomainAWSResourceMaterialization's phase.
//
// The exported surface is [NodeMaterializationDomainDefinition],
// [IdentityMaterializationDomainDefinition],
// [EC2InstanceNodeMaterializationHandler],
// [EC2InstanceIdentityMaterializationHandler], [EC2InstanceNodeWriter],
// [EC2InstanceIdentityNodeWriter], [ExtractEC2InstanceNodeRows],
// [ExtractEC2InstanceNodeRowsWithSkips], [ExtractEC2InstanceIdentityNodeRows],
// and [EC2InstanceIdentityNodesNotReadyFailureClass]. This package never
// imports internal/reducer.
package instance
