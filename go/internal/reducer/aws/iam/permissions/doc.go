// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package permissions projects AWS IAM permission facts into exact CAN_PERFORM
// (catalogued sensitive actions on scanned resources) and additive Phase 2
// CAN_PERFORM_BROAD grants (wildcard, service-full, admin, resource-wildcard,
// and NotAction/NotResource permissions linked to :IAMWildcardScope nodes).
// CAN_ASSUME trust-graph edges now run as the bundled correlation-pack/v1
// pack aws/iam_can_assume.yaml on the shared rule-pack handler.
//
// The family owns [IAMCanPerformMaterializationHandler], registered
// additively through [PerformMaterializationDomainDefinition]. It is additive
// rather than default because it needs an explicitly wired edge writer
// ([IAMCanPerformEdgeWriter], plus optional Phase 2 [IAMBroadGrantWriter])
// and a fact loader; registering it without them would accept intents and
// drop every one.
//
// The CAN_PERFORM slice is a deliberate under-approximation. An edge is
// emitted only when the grant is unconditioned, un-denied, and the target
// resolves to exactly one scanned CloudResource node of the expected type.
// Wildcards, ambiguity, conditions, permission boundaries, and unscanned
// targets all degrade to a counted skip, never to a guessed edge, so a
// CAN_PERFORM edge in the graph is a claim an operator can act on.
//
// AWS collector deployments may place IAM principals and permissions in a
// different 3-part regional (aws:<account>:<region>) or 4-part service-slice
// (aws:<account>:<region>:<slice>) scope from catalog target resources, so the
// CAN_PERFORM handler resolves exact identity-policy target ARNs not already
// present in local aws_resource envelopes across sibling scopes of the same
// account through [CrossScopeTargetLoader] (#6785, #12027). It commits the
// edges it can resolve first, then waits, bounded by the (scope, domain)
// readiness-wait ledger (scope.DecideWait), while a target sits in an
// uncommitted or never-activated pending sibling scope or while zero sibling
// scopes exist in ingestion_scopes for the target region (any region for
// regionless S3, yielding scope_unregistered). An unchanged wait polls only
// the missing ARNs. It never lets a cross-scope target satisfy a glob.
//
// [CatalogByAction] exposes the closed CAN_PERFORM action catalog. The reducer
// root's INVOKES_CLOUD_ACTION intent builder reads it as a defense-in-depth
// check that a code call site can never name an action outside the reviewed
// vocabulary.
//
// # Package boundary
//
// Imports point strictly downward: this package reaches [reducercontract],
// [join], [scope], [decode], [load], [readiness], [policy],
// [payload], [schema], internal/facts, internal/graph/edgetype,
// internal/telemetry, internal/truth, and the factschema SDK, and never the
// parent internal/reducer package. See README.md in this directory before
// adding an import.
//
// # Observability
//
// The CAN_PERFORM handler emits eshu_dp_iam_can_perform_edges_total (by
// resolution_mode), eshu_dp_iam_can_perform_skipped_total (by skip_reason),
// and eshu_dp_iam_can_perform_conditioned_total (by confidence), plus
// eshu_dp_iam_can_perform_cross_scope_targets_total (by outcome) and
// eshu_dp_reducer_readiness_waits_total (by domain and outcome) for the
// cross-scope target lookup (committing evaluations only) and its
// commit-first wait (deferred, abandoned, settled_missing). Facts rejected
// for a malformed payload increment the shared
// eshu_dp_reducer_input_invalid_facts_total counter, and the reducer
// executions that run this handler stay covered by
// eshu_dp_reducer_executions_total and eshu_dp_reducer_run_duration_seconds.
// CAN_ASSUME execution is covered by the shared rule-pack instruments
// eshu_dp_rule_pack_outputs_total, eshu_dp_rule_pack_skipped_total, and
// eshu_dp_rule_pack_stage_duration_seconds.
package permissions
