// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package failure

import contractfailure "github.com/eshu-hq/eshu/go/internal/contract/failure"

// ErrWorkSuperseded reports that a claimed projector generation was replaced
// by a newer same-scope generation and should stop without acking or failing.
// Heartbeat returns it for a live older generation. Ack returns it when the
// generation is already superseded: Ack refused to re-activate it and marked
// the work item superseded (#7130).
var ErrWorkSuperseded = contractfailure.ErrWorkSuperseded

// ErrWorkClaimLost reports that another attempt now owns a claimed projector
// work item, or that it reached a terminal state, so this attempt must drop it
// without acking or failing. The current owner completes the generation.
var ErrWorkClaimLost = contractfailure.ErrWorkClaimLost

// ErrWorkAckDeferred reports that Ack could not take the scope row within its
// lock timeout, usually because an ingestion commit for the same scope holds it
// while streaming facts. Ack changed nothing and the attempt still owns the
// work item, so the caller renews the lease and retries the Ack.
var ErrWorkAckDeferred = contractfailure.ErrWorkAckDeferred

// ErrWorkClaimConflict reports that a claim statement lost a transient
// database lock conflict (deadlock or serialization failure) on every bounded
// retry. The statement rolled back, so no work item changed; the worker waits
// one poll interval and claims again instead of stopping its siblings.
var ErrWorkClaimConflict = contractfailure.ErrWorkClaimConflict

// ErrWorkWriteMarkerDeferred reports that the projection write-start marker
// (#7389) could not lock its own generation row within its lock timeout,
// usually because an ingestion commit for a newer generation of the scope is
// retiring it. The marker changed nothing and the attempt has not written the
// graph, so the caller re-runs the marker while its heartbeat keeps the lease.
var ErrWorkWriteMarkerDeferred = contractfailure.ErrWorkWriteMarkerDeferred

// ErrWorkWriteMarkerFenceBusy reports that the projection write-start marker
// found its scope's claim fence row busy (#7819): an in-flight claim owns the
// scope, so the marker defers in milliseconds instead of committing a marker
// the claim's snapshot cannot see. It wraps ErrWorkWriteMarkerDeferred, so
// callers that only classify re-run versus refuse keep working; callers that
// distinguish deferral causes match this first.
var ErrWorkWriteMarkerFenceBusy = contractfailure.ErrWorkWriteMarkerFenceBusy
