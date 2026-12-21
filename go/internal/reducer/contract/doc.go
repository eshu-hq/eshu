// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package contract defines the dependency-neutral reducer registry vocabulary.
//
// Reducer family packages import these domain constants, intent, result,
// ownership, handler, and container-image identity outcome and fact-kind
// contracts without importing the parent reducer package. The parent package
// aliases this surface for compatibility and retains registry assembly,
// runtime execution, queue behavior, and backend wiring. ParseDomain accepts
// the known validation identifiers, including the three reserved
// non-registrable identifiers; shared-projection constants remain names for
// their dedicated runners.
//
// [IsRetryable] is the queue's retry question. An explicit [RetryableError]
// decides it; without one, only a transient PostgreSQL SQLSTATE
// ([TransientSQLState], issue #12694) is retryable, read through a
// SQLState() accessor so this package imports no driver.
//
// [PayloadKeyZeroRefresh] and [IsZeroRefresh] (issue #12436) mark a
// zero-refresh intent: the projector emits one for a complete generation with
// zero facts for a read-model lane, and the lane's handler probes for prior
// rows before it loads facts.
//
// [PayloadKeyScopeRetirement] and [IsScopeRetirement] (issue #9071) mark an
// explicit scope-retirement intent: the projector emits one for an empty
// security_alert retirement generation carrying shard.RetirementFreshnessHint,
// and the security-alert handler runs the fenced scanning-readmodel purge.
//
// [ProjectionDomains] (issue #6061) is the complete shared/edge projection
// domain enumeration the reducer root's AllDomains reads for the capability
// surface inventory. [RationaleEvidenceSource] is the rationale EXPLAINS edge
// family's evidence_source, kept separate from the shared-projection
// runner's global source because a promoted edge domain keeps its handler's
// original evidence source. [GraphQueryRunner] is a read-only graph query
// port (context plus a Cypher string in, rows out) that a family or the root
// backfill orchestrator accepts to run bounded lookups without depending on
// any specific graph driver.
//
// [GenerationFreshnessCheck] distinguishes a superseded generation from one
// still pending, either before first activation or newer than the active one.
// The pending generation returns
// [GenerationNotYetActiveError], a retryable error self-classified as
// [GenerationActivationNotReadyFailureClass], so the durable queue retries the
// intent until its generation activates instead of acking it as superseded
// (issue #6686).
//
// [ActiveGenerationID] resolves a scope's active generation for the one
// scope-keyed domain whose superseded intent the runtime rebinds onto the
// successor generation instead of dropping (issue #10106); activation
// churn past the rebind budget returns [GenerationRebindExhaustedError],
// retryable under the same non-counting failure class.
//
// [DecideFirstGenerationRetract] (issue #8167) is the one predicate the
// first-generation retract skip shares: only a first attempt whose
// [PriorGenerationCheck] finds no strictly older generation skips, and the
// [RetractDecision] carries one of the closed [RetractReasons] for callers to
// record on their span and completion log.
//
// [ResolvedReadFingerprint] and [DeployableUnitReopenFingerprintRecorder]
// (issue #8283) carry the input fingerprint of a deployable_unit_correlation
// run's corpus-fenced read from the store to the claim-fenced success write
// the deferred-maintenance reopen gate compares against. The value is opaque
// and computed in SQL; this leaf only names its shape.
//
// [CloudResourceNodeRetracter], [CloudAdmissionNotReadyFailureClass], and
// [ClassifyCloudRetractError] share the generation-diff node retraction
// port and non-counting admission-drain deferral mapping with cloud reducer
// subpackages (issue #12303).
package contract
