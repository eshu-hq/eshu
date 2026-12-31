// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"fmt"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion/reopen"
)

// RecordContainerIdentityReopenEpoch stores the identity epoch of a
// container_image_identity run that is about to succeed (#10878), fenced on
// the exact claim. It returns an error wrapping
// reducercontract.ErrExecutionClaimRejected when the claim no longer holds the
// item or a later claim already recorded a row.
func (s IngestionStore) RecordContainerIdentityReopenEpoch(
	ctx context.Context,
	workItemID string,
	claimedAt time.Time,
	epoch reducercontract.ContainerIdentityReopenEpoch,
) error {
	var maxObservedAt any
	if epoch.EpochMaxObservedAt != nil {
		maxObservedAt = epoch.EpochMaxObservedAt.UTC()
	}
	result, err := s.database.ExecContext(ctx, reopen.RecordContainerIdentityReopenEpochQuery,
		workItemID, claimedAt.UTC(), epoch.EpochCount, maxObservedAt,
		epoch.EpochFingerprint, reducercontract.ContainerImageIdentityLogicVersion,
	)
	if err != nil {
		return fmt.Errorf("record container identity reopen epoch: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("record container identity reopen epoch: rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("record container identity reopen epoch for %s: %w",
			workItemID, reducercontract.ErrExecutionClaimRejected)
	}
	return nil
}

// RecordKubernetesCorrelationReopenEpoch stores the OCI epoch a
// kubernetes_correlation_materialization run read, fenced on its exact claim
// (#12231). It returns an error wrapping
// reducercontract.ErrExecutionClaimRejected when the claim no longer holds the
// item or a later claim already recorded a row.
func (s IngestionStore) RecordKubernetesCorrelationReopenEpoch(
	ctx context.Context,
	workItemID string,
	claimedAt time.Time,
	epoch reducercontract.KubernetesCorrelationReopenEpoch,
) error {
	var maxObservedAt any
	if epoch.EpochMaxObservedAt != nil {
		maxObservedAt = epoch.EpochMaxObservedAt.UTC()
	}
	result, err := s.database.ExecContext(ctx, reopen.RecordKubernetesCorrelationReopenEpochQuery,
		workItemID, claimedAt.UTC(), epoch.EpochCount, maxObservedAt,
		epoch.EpochFingerprint, reducercontract.KubernetesCorrelationMaterializationLogicVersion,
	)
	if err != nil {
		return fmt.Errorf("record kubernetes correlation reopen epoch: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("record kubernetes correlation reopen epoch: rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("record kubernetes correlation reopen epoch for %s: %w",
			workItemID, reducercontract.ErrExecutionClaimRejected)
	}
	return nil
}

// RecordKubernetesTopologyReopenEpoch stores the bridge-target epoch a
// kubernetes_topology_materialization run read, fenced on its exact claim
// (#12231). It returns an error wrapping
// reducercontract.ErrExecutionClaimRejected when the claim no longer holds the
// item or a later claim already recorded a row.
func (s IngestionStore) RecordKubernetesTopologyReopenEpoch(
	ctx context.Context,
	workItemID string,
	claimedAt time.Time,
	epoch reducercontract.KubernetesTopologyReopenEpoch,
) error {
	var maxObservedAt any
	if epoch.EpochMaxObservedAt != nil {
		maxObservedAt = epoch.EpochMaxObservedAt.UTC()
	}
	result, err := s.database.ExecContext(ctx, reopen.RecordKubernetesTopologyReopenEpochQuery,
		workItemID, claimedAt.UTC(), epoch.EpochCount, maxObservedAt,
		epoch.EpochFingerprint, reducercontract.KubernetesTopologyMaterializationLogicVersion,
	)
	if err != nil {
		return fmt.Errorf("record kubernetes topology reopen epoch: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("record kubernetes topology reopen epoch: rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("record kubernetes topology reopen epoch for %s: %w",
			workItemID, reducercontract.ErrExecutionClaimRejected)
	}
	return nil
}
