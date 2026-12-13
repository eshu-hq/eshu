// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package crossrepo resolves cross-repository relationships from persisted
// evidence facts and emits the durable repo-dependency projection intents the
// shared projection later turns into graph edges.
//
// The family owns one handler, CrossRepoRelationshipHandler, and the pipeline
// behind it: the handler loads evidence facts and assertions, runs
// relationships.Resolve, persists candidates and resolved edges for the audit
// trail, then converts the resolved set into shared projection intent rows
// (buildResolvedEdgeIntentRows, exported for Ifá as
// ExtractRepoDependencyIntentRows) or, for a source repo that resolved to
// nothing, retraction rows (buildResolvedEdgeRetractionIntentRows). Two pure
// classifiers shape what those rows carry:
// resolvedRelationshipEvidenceArtifacts builds the bounded EvidenceArtifact
// summaries, and resolvedRelationshipEvidenceType /
// resolvedRelationshipSourceTool derive the edge's evidence_type and
// source_tool tokens from its primary evidence kind.
//
// The handler writes a generation through
// RepoDependencyIntentWriter.ReplaceRepoDependencyGenerationIntents (#12724),
// not a plain upsert, because a same-generation rerun can shrink the resolved
// set (the deferred backfill retracts terraform_remote_state evidence under the
// reader's active generation). The replace prunes the generation's write
// intents, resolved rows, and candidates outside the new set, reopens the
// retract row of each acceptance unit that lost a row, and returns every
// repository, source or target, that any replace of the generation took a row
// from. That set is read back from
// the retract rows, so the completion wake re-derives it after a crash.
// Candidates and resolved rows persist inside the same replace transaction,
// and a claimed run carries its RepoDependencyReplaceClaim so the writer can
// reject a taken-over or expired claim with ErrExecutionClaimRejected before
// any write.
//
// CrossRepoEvidenceSource is exported because the Ifá assert gate partitions on
// it: workload materialization writes the identical
// (WorkloadInstance)-[:RUNS_ON]->(Platform) shape under a different
// evidence_source, so relationship type and endpoint labels cannot tell the two
// families' edges apart.
//
// # Own gate
//
// EvaluateOwnGate is the own-generation readiness gate of
// deployable_unit_correlation and workload_materialization (#6184), bounded by
// the deployment_mapping work item this package's handler runs (#7597). When
// the own relationship generation is inactive it reads that producer through a
// ProducerLookup: a dead-lettered producer returns the counting
// ProducerDeadLetteredError; when neither the producer row nor a
// relationship_generations row exists it defers for
// crossscope.ProducerReadinessMaxWait and then returns ProducerMissingError;
// every other state, including a non-active generation row (re-resolution),
// keeps the caller's non-counting deferral.
//
// # Package boundary
//
// Imports point strictly downward: this package reaches [reducercontract],
// [crossscope], [factload], [gpphase], [payloadcore], [sharedintent], internal/environment,
// internal/ghactionsref, internal/relationships, internal/telemetry and
// pkg/log, and never the parent internal/reducer package. The reducer root keeps
// compatibility aliases in the cross-repo stanza of compat_correlation.go so its own callers -- and
// cmd/reducer, internal/ifa/materializededges and internal/storage/cypher,
// which spell these names as reducer.X -- compile unchanged. That direction is
// root importing this family, never the reverse. See README.md in this
// directory before adding an import.
//
// # Observability
//
// Resolve emits these instruments, registered in internal/telemetry:
// eshu_dp_cross_repo_resolution_duration_seconds once per generation,
// eshu_dp_cross_repo_evidence_loaded_total after deduping the loaded evidence
// facts, eshu_dp_cross_repo_edges_resolved_total once per owned edge routed for
// materialization, eshu_dp_cross_repo_edges_dropped_total once per edge withheld
// by the ownership partition, and
// eshu_dp_cross_repo_activation_fenced_total when durable acceptance intents
// (or the generation replace) fail to commit and activation is fenced,
// eshu_dp_relationship_generation_retractions_total{kind} with intents_pruned,
// resolved_pruned, candidates_pruned, and retract_reopened when a replace
// prunes rows, and
// eshu_dp_relationship_incremental_trigger_duration_seconds (trigger_kind="completion_wake")
// when post-activation correlation waking runs across newly resolved and prior
// active/superseded target repos (including empty-evidence retractions). Every
// Instruments access is nil-guarded, so a handler constructed without telemetry
// resolves normally and reports nothing.
package crossrepo
