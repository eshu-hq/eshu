// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// ProbeKubernetesTopologyReopenEpoch returns the bridge-target epoch the next
// kubernetes_topology_materialization run would read (#12231). The handler
// probes it before its cross-scope lookups and records that value, so a target
// that lands after the probe moves the epoch past the recorded one and the
// next deferred-maintenance pass re-opens the item. When an LSN-fenced standby
// reader is configured the read routes through it with primary fallback, like
// probeIdentityEpoch (#12031). EpochMaxObservedAt is always nil: the epoch
// deliberately carries no timestamp.
func (s *FactStore) ProbeKubernetesTopologyReopenEpoch(
	ctx context.Context,
) (reducercontract.KubernetesTopologyReopenEpoch, error) {
	if s.database == nil {
		return reducercontract.KubernetesTopologyReopenEpoch{}, fmt.Errorf("fact store database is required")
	}
	var probed activefacts.Epoch
	if s.lsnReader != nil && !s.impactStaticSnapshot {
		minLSN, err := pgshared.ResolveCurrentPrimaryWALMinLSN(ctx, s.database)
		if err != nil {
			return reducercontract.KubernetesTopologyReopenEpoch{}, fmt.Errorf("probe kubernetes topology epoch: %w", err)
		}
		err = s.lsnReader.ReadAtOrAfterLSN(ctx, minLSN, func(attemptCtx context.Context, queryer db.Queryer) error {
			attempt, probeErr := activefacts.QueryEpochWithQuery(attemptCtx, queryer, pgshared.ProbeKubernetesTopologyReopenEpochQuery)
			if probeErr != nil {
				return probeErr
			}
			probed = attempt
			return nil
		})
		if err != nil {
			return reducercontract.KubernetesTopologyReopenEpoch{}, err
		}
	} else {
		var err error
		probed, err = activefacts.QueryEpochWithQuery(ctx, s.database, pgshared.ProbeKubernetesTopologyReopenEpochQuery)
		if err != nil {
			return reducercontract.KubernetesTopologyReopenEpoch{}, err
		}
	}
	epoch := reducercontract.KubernetesTopologyReopenEpoch{
		EpochCount:       int64(probed.Count),
		EpochFingerprint: probed.ActiveFingerprint,
	}
	if !probed.MaxObservedAt.IsZero() {
		at := probed.MaxObservedAt.UTC()
		epoch.EpochMaxObservedAt = &at
	}
	return epoch, nil
}
