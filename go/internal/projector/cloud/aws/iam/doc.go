// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package iam builds the AWS IAM materialization reducer intents from one
// immutable scope generation. Four family builders share this package,
// each decoding its own aws_iam_permission / aws_resource slice through a
// dedicated factschema seam and projecting conservative edges between
// committed IAM CloudResource nodes under the shared
// aws_resource_materialization entity key:
//
//   - BuildIAMCanAssumeMaterializationReducerIntent projects
//     CAN_ASSUME edges from role trust statements;
//   - BuildIAMCanPerformMaterializationReducerIntent projects
//     CAN_PERFORM edges from identity and resource-policy statements;
//   - BuildIAMEscalationMaterializationReducerIntent projects
//     conservative CAN_ESCALATE_TO edges from identity statements;
//   - BuildIAMInstanceProfileRoleMaterializationReducerIntent projects
//     HAS_ROLE edges from instance-profile role_arns.
//
// Trust statements and identity statements are owned by different
// builders and never double-counted; malformed facts never fail a
// build. Root projector assembly owns lookup construction and
// lifetime, invocation order, queue writes, retries, and telemetry.
//
// CAN_ASSUME trust statements: when at least one
// aws_iam_permission fact decodes as a role trust statement (policy_source
// "trust"), the builder asks the reducer to project the generation's trust statements
// into canonical CAN_ASSUME edges between committed IAM CloudResource nodes.
// Identity-policy statements and facts whose payload fails the typed decode are
// skipped as candidates, so an identity-only generation enqueues nothing and a
// malformed fact never fails the build. The intent shares the
// aws_resource_materialization entity key with the AWS node builders so the
// edge handler gates on the same canonical-nodes-committed phase and never
// projects a trust edge before its role and user endpoints exist. Root
// projector assembly owns lookup construction and lifetime, invocation order,
// queue writes, retries, and telemetry.
//
// CAN_PERFORM statements: when at least one aws_iam_permission
// fact decodes as a trustable identity statement (policy_source "inline" or
// "attached_managed") or at least one aws_resource_policy_permission fact
// decodes, the builder asks the reducer to project the generation's identity and
// resource-policy permission statements into conservative CAN_PERFORM edges
// between committed IAM CloudResource nodes (issue #1134 PR4a/PR4b). A trust
// statement (policy_source "trust", owned by CAN_ASSUME) and any fact whose
// payload fails the typed decode are skipped as candidates, so a generation
// with only trust statements enqueues nothing and a malformed fact never
// fails the build. The intent shares the aws_resource_materialization entity
// key with the AWS node builders and the CAN_ASSUME trust-statement builder so
// the edge handler gates on the same canonical-nodes-committed phase and never
// projects a CAN_PERFORM edge before its principal and resource endpoints
// exist. Root projector assembly owns lookup construction and lifetime,
// invocation order, queue writes, retries, and telemetry.
//
// Privilege-escalation statements: when at least one
// aws_iam_permission fact decodes as an identity statement (policy_source
// "inline" or "attached_managed"), the builder asks the reducer to project the
// generation's identity statements into conservative CAN_ESCALATE_TO edges
// between committed IAM CloudResource nodes (#6228). A trust statement
// (policy_source "trust", owned by CAN_ASSUME) and any fact whose payload
// fails the typed decode are skipped as candidates, so a generation with
// only trust statements enqueues nothing and a malformed fact never fails
// the build. Either effect qualifies: an Allow can arm a catalog primitive
// and a Deny contributes to the grant's deny set. The intent shares the
// aws_resource_materialization entity key with the AWS node builders and
// the sibling assume/perform builders so the edge handler gates on the same
// canonical-nodes-committed phase and never projects a CAN_ESCALATE_TO edge
// before its principal and target endpoints exist. Root projector assembly
// owns lookup construction and lifetime, invocation order, queue writes,
// retries, and telemetry.
//
// Instance-profile observations: when the
// generation carries an aws_resource fact whose decoded resource_type is
// aws_iam_instance_profile, it asks the reducer to project the profiles'
// role_arns into canonical CloudResource HAS_ROLE edges (issue #1299). The
// trigger anchors to the first instance-profile fact even when role_arns is
// empty, because a no-role generation still has to retract stale reducer-owned
// HAS_ROLE edges from a prior generation. The intent shares the
// aws_resource_materialization entity key with the AWS node builders so the
// edge handler gates on the same canonical-nodes-committed phase and never
// writes an edge before the profile and role CloudResource nodes commit. The
// package decodes aws_resource through its own sdk/go/factschema seam
// (factschema_decode_aws.go) rather than root projector's wrapper. Root
// projector assembly owns lookup construction and lifetime, invocation order,
// queue writes, retries, and telemetry.
package iam
