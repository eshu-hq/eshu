// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package queuestore holds the failure-classification and retry-backoff
// helpers shared by the Postgres projector and reducer work queues. It is
// the `queue/` leaf of the storage/postgres split (#6693); the queue types
// themselves (ProjectorQueue, ReducerQueue) stay in the parent postgres
// package until their own later #6693 moves (queue/projector/,
// queue/reducer/).
//
// QueueFailureMetadata and DeadLetterTriageMetadata reconcile a failure
// cause into the durable failure_class, message, and details values written
// to a work item's row: a self-classifying error (one implementing an
// unexported FailureClass()/FailureDetails() pair, e.g.
// GraphWriteTimeoutError) keeps its own curated class and details, and
// DeadLetterTriageMetadata otherwise falls back to the operator-facing
// triage class and details from internal/projector/failure.TriageFailure.
//
// Both bound what they return (#7407): the message to MaxFailureMessageBytes
// and the details to MaxFailureDetailsBytes. Longer text keeps a prefix cut on
// a rune boundary and ends in "...[truncated: <original> bytes, kept <n>]",
// counted inside the limit. failure_class is not bounded.
// BoundedFailureClassLabel bounds a failure_class metric label to a lowercase
// identifier of at most 64 characters, returning FailureClassOtherLabel for
// anything else (#7386). It bounds only the label; the stored class is unchanged.
//
// ComputeRetryDelay returns the exponential-backoff-with-jitter delay to add
// to "now" when scheduling a retry (issue #4450), replacing the historical
// fixed-delay behavior that let many simultaneously-failing work items
// reconverge on the exact same visible_at and self-reinforce into a retry
// storm. DefaultRetryMaxDelayFallback and DefaultJitterSource are the
// production defaults a queue falls back to when its caller leaves
// MaxRetryDelay/JitterSource unset.
//
// OutstandingStatusesSQL is the single-sourced SQL list of the fact_work_items
// statuses that keep the queue from draining (#13218): pending, retrying,
// claimed, running. Both content search index drain predicates probe status
// IN (OutstandingStatusesSQL), so terminal rows that never run again (failed,
// dead_letter, superseded) do not hold the drain open. It must stay identical
// to the keep branch of ReopenedAtUpsertValue and RequeueReasonUpsertValue.
// It is SQL text, not a query.
//
// ReopenedAtUpsertValue is the shared SQL value the fact_work_items re-drive
// upserts (reconcile re-projection, generation-liveness re-drive, zombie heal,
// refinalize) assign to reopened_at (#9320): the upsert's timestamp when the
// conflicting row had finished, its existing reopened_at when the row was
// still pending, retrying, claimed, or running. It is SQL text, not a query.
//
// ReplayRetryAllowanceAssignments is the SET-list fragment carried by the five
// writers that move a terminal fact_work_items row back to pending while
// keeping attempt_count: the three operator replay paths (#11182), the
// poison-liveness auto-retry sweep (#11217), and the activation wake
// re-enqueue (activationWakeSetClause, #11184). It sets a projector or
// reducer row's replay_attempt_baseline to its kept attempt_count (#11184),
// resets admission_wait_attempts and source_paced_waits, and consumes
// cross_scope_replay_required: the replayed run IS the owed rerun, so a flag
// a #11159 unsafe fail preserved must not fire again (#11159). The row gets
// a new row's retries while attempt_count stays the claim fence. It is SQL
// text, not a query.
//
// Requeue-reason helpers (#11615) live in reopen_stamp.go beside
// ReopenedAtUpsertValue: RequeueReasonSetAssignment,
// RequeueReasonScheduleValue, RequeueReasonUpsertValue, and
// RequeueReasonStageGatedValue. They take the already-validated SQL literal
// (telemetry.RequeueReason.SQLLiteral) so this leaf stays free of the
// telemetry import while every writer shares one CASE discipline.
//
// Every function here is pure: none read rows, write rows, or hold locks.
// This package must not import the parent postgres package or
// storage/postgres/poison; both import it.
package queuestore
