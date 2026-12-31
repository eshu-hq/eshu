// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package containerimage

import (
	"context"
	"fmt"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// The container_image_identity changed-evidence gate (#10878, first domain).
//
// A succeeded container_image_identity item records the identity epoch its
// run read (container_identity_reopen_epochs, migration 318): the count, max
// observed_at, and ordered-set SHA-256 the probe query already returns for
// the active identity set. The deferred-maintenance reopen recomputes the
// epoch once per pass in a MATERIALIZED CTE and re-opens the item only when
// the row is missing, the logic version moved, or any epoch field differs.
// The epoch covers the active identity set fleet-wide, so a quiet fleet
// converges the whole domain to skips; any active-set change moves the
// epoch and re-opens every recorded item, which then re-derives through the
// already-shared once-per-epoch fleet load (IdentityEpochCache).
//
// The epoch CTE reuses activefacts.ProbeIdentityEpochQuery verbatim
// (parenthesized), so the gate can never probe a different set than the cache;
// the TestIdentityEpoch* locks on that query keep applying. The max
// observed_at compares as epoch milliseconds: the probe returns timestamptz,
// the record path stores the same instant, and SQL-side NULL (empty set)
// matches a NULL recorded value while a recorded zero time never equals NULL.

// ProbeIdentityEpoch returns the epoch probe for the identity fact set.
// When an LSN-fenced standby reader is configured (and the store is not pinned
// inside an outer snapshot), the read-only probe is routed through env.LSN
// fenced on the primary's current WAL LSN with transparent primary fallback on
// standby lag or 40001 recovery conflict (#12031).
func ProbeIdentityEpoch(ctx context.Context, env activefacts.Env) (activefacts.Epoch, error) {
	if env.DB == nil {
		return activefacts.Epoch{}, fmt.Errorf("fact store database is required")
	}
	if env.LSN != nil && !env.StaticSnapshot {
		minLSN, err := pgshared.ResolveCurrentPrimaryWALMinLSN(ctx, env.DB)
		if err != nil {
			return activefacts.Epoch{}, fmt.Errorf("probe identity epoch: %w", err)
		}
		var epoch activefacts.Epoch
		err = env.LSN.ReadAtOrAfterLSN(ctx, minLSN, func(attemptCtx context.Context, queryer db.Queryer) error {
			epoch = activefacts.Epoch{}
			probed, probeErr := QueryIdentityEpoch(attemptCtx, queryer)
			if probeErr != nil {
				return probeErr
			}
			epoch = probed
			return nil
		})
		if err != nil {
			return activefacts.Epoch{}, err
		}
		return epoch, nil
	}
	return QueryIdentityEpoch(ctx, env.DB)
}

// QueryIdentityEpoch runs the 7-arm container-image identity epoch probe on
// queryer.
func QueryIdentityEpoch(ctx context.Context, queryer db.Queryer) (activefacts.Epoch, error) {
	return activefacts.QueryEpochWithQuery(ctx, queryer, activefacts.ProbeIdentityEpochQuery)
}

// IdentitySnapshotProbeError marks an error from QueryIdentityEpoch executed
// inside a repeatable-read identity snapshot transaction (#12035). Unwrap keeps
// SQLSTATE 40001 and transport errors visible to LSNFencedReader standby
// fallback while letting IdentityEpochCache classify terminal probe errors as
// identity_epoch_unstable.
type IdentitySnapshotProbeError struct {
	Err error
}

// Error implements error.
func (e IdentitySnapshotProbeError) Error() string { return e.Err.Error() }

// Unwrap returns the underlying probe error.
func (e IdentitySnapshotProbeError) Unwrap() error { return e.Err }

func activeIdentityLSNReader(env activefacts.Env) db.LSNFencedReader {
	if env.StaticSnapshot {
		return nil
	}
	return env.LSN
}

// LoadIdentityFactsWithEpochSnapshot streams active identity facts and probes
// the active identity epoch inside a single read-only repeatable-read
// transaction (#12035, #13184). When env.LSN is configured (and not inside
// an outer impact snapshot), it routes through ReadAtOrAfterLSN with
// transparent primary fallback. Because the stream and epoch probe share one
// MVCC snapshot, concurrent multi-scope generation commits cannot tear results.
func LoadIdentityFactsWithEpochSnapshot(
	ctx context.Context,
	env activefacts.Env,
	recordProbeDuration func(time.Duration),
) ([]facts.Envelope, activefacts.Epoch, error) {
	var loaded []facts.Envelope
	var snapshotEpoch activefacts.Epoch
	err := pgshared.WithLSNFencedOrRepeatableRead(
		ctx,
		env.DB,
		activeIdentityLSNReader(env),
		func(lsnCtx context.Context) (string, error) {
			return pgshared.ResolveCurrentPrimaryWALMinLSN(lsnCtx, env.DB)
		},
		func(attemptCtx context.Context, queryer db.Queryer) error {
			attemptLoaded, loadErr := activefacts.ListActiveContainerImageIdentityFactsStream(attemptCtx, queryer)
			if loadErr != nil {
				return loadErr
			}
			probeStart := time.Now()
			probed, probeErr := QueryIdentityEpoch(attemptCtx, queryer)
			if recordProbeDuration != nil {
				recordProbeDuration(time.Since(probeStart))
			}
			if probeErr != nil {
				return IdentitySnapshotProbeError{Err: probeErr}
			}
			loaded = attemptLoaded
			snapshotEpoch = probed
			return nil
		},
	)
	if err != nil {
		return nil, activefacts.Epoch{}, err
	}
	return loaded, snapshotEpoch, nil
}

// ProbeContainerIdentityEpoch returns the identity epoch the next
// container_image_identity run would read: the count, max observed_at, and
// ordered-set fingerprint of the active identity set. MaxObservedAt is nil
// on an empty set. The container handler records this value after its
// durable write so the deferred-maintenance reopen can skip the item while
// the fleet-wide epoch is unchanged (#10878).
func ProbeContainerIdentityEpoch(
	ctx context.Context,
	env activefacts.Env,
) (reducercontract.ContainerIdentityReopenEpoch, error) {
	probe, err := ProbeIdentityEpoch(ctx, env)
	if err != nil {
		return reducercontract.ContainerIdentityReopenEpoch{}, err
	}
	epoch := reducercontract.ContainerIdentityReopenEpoch{
		EpochCount:       int64(probe.Count),
		EpochFingerprint: probe.ActiveFingerprint,
	}
	if !probe.MaxObservedAt.IsZero() {
		at := probe.MaxObservedAt.UTC()
		epoch.EpochMaxObservedAt = &at
	}
	return epoch, nil
}
