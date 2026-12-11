// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package activation stores the durable exact-generation activation
// obligations of issue #7584 in the activation_obligations table.
//
// A quiet repository generation can be activated by ProjectorQueue.Ack after
// the ingester's last deferred-maintenance pass already ran. Nothing then
// publishes that generation's backward_evidence_committed phase, and every
// deployment_mapping row for it waits on the not-ready retry schedule. The
// obligation makes the gap durable: Insert runs inside the Ack transaction,
// so an obligation exists exactly when an activation commits, and a leased
// consumer in the resolution engine settles it.
//
// Store.Claim leases the next open obligation (FOR NO KEY UPDATE SKIP
// LOCKED, database clock, lease owner plus a claim_token that increases on
// every claim), prioritizing fresh pending rows ahead of expired leased retries
// and rotating expired retries in lease_until order so failing or held rows
// cannot head-of-line starve newer activations. Store.Finalize settles a
// claimed obligation in one transaction, taking the scope row before the
// obligation row (the Ack lock order): it retires the obligation as obsolete
// when the scope's pointer moved to another generation or is NULL, retires it
// as inapplicable (and wakes parked deployment_mapping rows for that exact
// generation) when the exact generation's phase is absent and it has no
// repository fact (no pass can ever publish one), refuses when the phase is
// absent otherwise, wakes up to WakeBatchLimit waiting deployment_mapping rows
// of that exact generation, keeps the obligation open while a handler for the
// generation is still claimed or running or more waiting rows remain, and
// completes it under the lease fence otherwise. A work_pending outcome
// shortens the lease to WorkPendingRetryDelay in the wake's transaction, so
// the consumer reclaims and re-finalizes the row at poll cadence instead of
// after the full claim lease (#12581); phase_not_ready keeps its lease.
// Finalize never publishes a phase and never runs maintenance; the caller
// runs maintenance between Claim and Finalize through its own port. Store.RetireInapplicable retires a
// claimed obligation as inapplicable under the same locks and fence (and wakes
// parked deployment_mapping rows) when the maintainer reports that no
// repository maps to the owed partition. IsInapplicable
// performs a PK lookup so cross-repo resolution can bypass the
// backward_evidence_committed gate once an obligation has terminally retired
// as inapplicable.
//
// Store.CatchUp owes obligations, one bounded keyset page of scopes at a
// time, to active repository generations that have neither an obligation
// nor their phase. Store.Prune deletes finished obligations older than a
// retention window, oldest first, bounded per call. Store.Stats reads the
// per-state census and the oldest open obligation's age for gauges.
//
// RunnerStore adapts Store to the resolution engine's consumer port,
// reducer/maintenance/obligation.Store.
//
// The producer family beside it (InsertProducerActivation,
// ClaimProducerActivation, BeginProducerSettle, PruneProducer,
// StatsProducer) owes, leases, settles, prunes and counts the
// producer_activation_obligations rows ProjectorQueue.Ack writes for every
// activated generation (#7635). The settle retires generations without
// producer evidence as inapplicable, reopens the dependent consumers of
// the rest, and completes under the same token-fenced claim shape; there is
// no catch-up (see StatsProducer for why one would re-owe every pruned
// generation). The production consumer
// port is postgres.ProducerActivationRunnerStore in the parent package (the
// settle needs IngestionStore, which this package cannot import).
//
// The package imports the db contracts and reducer/maintenance, never the
// parent postgres package, so ProjectorQueue.Ack can call Insert.
package activation
