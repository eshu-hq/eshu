// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readiness

import "time"

// RuntimeProducerState counts one repository's producer work items at its
// active generation, by queue status. Total counts every status, terminal
// ones included, so a zero Total means the repository has no producer work at
// its active generation.
type RuntimeProducerState struct {
	Pending  int
	Retrying int
	Claimed  int
	Running  int
	Total    int
	// NewestInFlightWorkableAt is the latest last-workable time across the
	// repository's in-flight producer rows. A row's last-workable time is
	// GREATEST(COALESCE(reopened_at, created_at), COALESCE(last_attempt_at,
	// created_at), COALESCE(visible_at, created_at), COALESCE(claim_until,
	// created_at)): the latest of its cycle start, last claim, scheduled
	// visibility, and lease expiry. It can lie in the future while a retry
	// backoff sleeps or a lease is live. It is zero when no producer row is in
	// flight.
	NewestInFlightWorkableAt time.Time
	// NewestInFlightClaimUntil is the latest lease end (claim_until) across
	// the repository's in-flight producer rows. claim_until is set only on
	// claimed and running rows, so it is zero when none holds a lease.
	NewestInFlightClaimUntil time.Time
	// RunsOnIntentsPending counts the repository's repo_dependency
	// shared_projection_intents rows with relationship_type RUNS_ON that are
	// not completed (#8169). Total does not include them.
	RunsOnIntentsPending int
	// NewestRunsOnIntentCreatedAt is the latest created_at across those
	// pending intents, the intent's elapsed-bound anchor. It is zero when none
	// is pending.
	NewestRunsOnIntentCreatedAt time.Time
}

// RuntimeSharedIntentProducerDomainNames returns the shared-intent
// projection domain names whose pending RUNS_ON intents the service
// catalog runtime fence waits on.
func RuntimeSharedIntentProducerDomainNames() []string {
	return []string{"repo_dependency"}
}

// InFlight reports how many producer work items and pending RUNS_ON intents
// are not yet terminal.
func (s RuntimeProducerState) InFlight() int {
	return s.Pending + s.Retrying + s.Claimed + s.Running + s.RunsOnIntentsPending
}

// WorkableAnchor is the later of the in-flight producer rows' last-workable
// time and the pending RUNS_ON intents' newest created_at: the bound counts
// from the most recent sign of life of either producer. It is zero only when
// neither is known.
func (s RuntimeProducerState) WorkableAnchor() time.Time {
	if s.NewestRunsOnIntentCreatedAt.After(s.NewestInFlightWorkableAt) {
		return s.NewestRunsOnIntentCreatedAt
	}
	return s.NewestInFlightWorkableAt
}
