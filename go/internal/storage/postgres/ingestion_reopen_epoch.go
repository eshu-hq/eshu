// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
)

// kubernetesCorrelationCurrentEpochCTE recomputes the OCI epoch once per reopen
// pass, positionally named like containerIdentityCurrentEpochCTE.
var kubernetesCorrelationCurrentEpochCTE = `, current_epoch(cnt, max_observed, fingerprint) AS MATERIALIZED (
  ` + activefacts.ProbeKubernetesCorrelationOCIEpochQuery + `
)
`

// listKubernetesCorrelationReopenCandidatesQuery is the OCI-epoch-gated reopen
// listing for kubernetes_correlation_materialization (#12231).
var listKubernetesCorrelationReopenCandidatesQuery = epochReopenCandidatesQuery(
	kubernetesCorrelationCurrentEpochCTE, reducercontract.KubernetesCorrelationMaterializationLogicVersion,
)

// recordKubernetesCorrelationReopenEpochQuery is the claim-fenced OCI epoch
// upsert for kubernetes_correlation_materialization; same parameters as
// recordContainerIdentityReopenEpochQuery.
var recordKubernetesCorrelationReopenEpochQuery = recordEpochReopenQuery("kubernetes_correlation_materialization")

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
	result, err := s.database.ExecContext(ctx, recordKubernetesCorrelationReopenEpochQuery,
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

// probeKubernetesTopologyReopenEpochQuery is the bridge-target epoch the
// kubernetes_topology_materialization reopen gate compares (#12231, #13458).
// Its tokens are the producers whose committed output the live-topology bridges
// join against: succeeded reducer work items for the AWS resource, EC2
// instance node, DNS record, and workload materialization domains on the
// scope's ACTIVE generation (token domain:scope_id:generation_id), committed
// kubernetes_topology_materialization work items on active generations (so a
// hub cluster committing a new generation of KubernetesGitOpsApplication nodes
// reopens spoke scopes), plus every active git scope generation (token
// repository:scope_id:generation_id), because the projector commits Repository
// nodes before that generation activates. A bridge target landing or changing
// generation adds or swaps a token.
//
// The kubernetes_topology_materialization arm admits a row when either
// w.status = 'succeeded' OR a row already exists in
// container_identity_reopen_epochs for w.work_item_id. Filtering solely on
// w.status = 'succeeded' would drop a reopened spoke's own token while its
// same-generation reopen is pending/running, causing it to record an epoch
// missing itself and loop forever; keying on the recorded epoch row keeps the
// token stable across same-generation reopens once a generation has committed
// its first topology run.
//
// One bounded exception: a generation's first topology run has no recorded
// epoch row while in flight, so it records an epoch missing itself (E0);
// succeeding adds its token (E1 != E0) and re-opens it exactly once. That
// run holds an epoch row, so its token stays (E2 == E1, E3 == E2) and it
// quiesces. TestKubernetesTopologyReopenEpochSemanticsAndPlanLive proves it.
//
// workload_materialization also carries its run marker: the claim stamp
// last_attempt_at, rendered as integer microseconds since the epoch so the
// fingerprint does not depend on the session TimeZone, and empty while the
// item was never claimed. Its WorkloadInstance output reads resolved
// relationships from other scopes, so a same-generation replay can change
// what the bridges bind to. Every claim strictly advances last_attempt_at;
// attempt_count cannot mark a run because every reopen resets it to 0 and
// the next claim sets it back to 1. The other producers' output is a function
// of their generation, so their same-generation replays move nothing. The
// replay cannot loop: a topology run writes only graph edges and its own epoch
// row, and none of that feeds the workload_materialization fingerprint.
//
// max_observed is a constant NULL. It returns exactly one (cnt bigint,
// max_observed timestamptz, fingerprint text) row, the shape
// queryEpochWithQuery and epochReopenCandidatesQuery expect.
const probeKubernetesTopologyReopenEpochQuery = `
SELECT
    COUNT(*)::bigint AS cnt,
    NULL::timestamptz AS max_observed,
    encode(sha256(convert_to(COALESCE(string_agg(token, '|' ORDER BY token), ''), 'UTF8')), 'hex') AS fingerprint
FROM (
    SELECT DISTINCT w.domain || ':' || w.scope_id || ':' || w.generation_id
        || CASE
               WHEN w.domain = 'workload_materialization'
                   THEN ':' || COALESCE((extract(epoch FROM w.last_attempt_at) * 1000000)::bigint::text, '')
               ELSE ''
           END AS token
    FROM ingestion_scopes AS s
    JOIN scope_generations AS g
      ON g.scope_id = s.scope_id
     AND g.generation_id = s.active_generation_id
     AND g.status = 'active'
    JOIN fact_work_items AS w
      ON w.scope_id = s.scope_id
     AND w.generation_id = s.active_generation_id
    WHERE s.status = 'active'
      AND w.stage = 'reducer'
      AND w.status = 'succeeded'
      AND w.domain IN ('aws_resource_materialization', 'ec2_instance_node_materialization', 'dns_record_materialization', 'workload_materialization')
    UNION ALL
    SELECT DISTINCT 'kubernetes_topology_materialization:' || w.scope_id || ':' || w.generation_id AS token
    FROM ingestion_scopes AS s
    JOIN scope_generations AS g
      ON g.scope_id = s.scope_id
     AND g.generation_id = s.active_generation_id
     AND g.status = 'active'
    JOIN fact_work_items AS w
      ON w.scope_id = s.scope_id
     AND w.generation_id = s.active_generation_id
    WHERE s.status = 'active'
      AND w.stage = 'reducer'
      AND w.domain = 'kubernetes_topology_materialization'
      AND (
          w.status = 'succeeded'
          OR EXISTS (
              SELECT 1
              FROM container_identity_reopen_epochs AS e
              WHERE e.work_item_id = w.work_item_id
          )
      )
    UNION ALL
    SELECT 'repository:' || s.scope_id || ':' || s.active_generation_id AS token
    FROM ingestion_scopes AS s
    JOIN scope_generations AS g
      ON g.scope_id = s.scope_id
     AND g.generation_id = s.active_generation_id
     AND g.status = 'active'
    WHERE s.source_system = 'git'
      AND s.status = 'active'
      AND s.active_generation_id IS NOT NULL
) AS bridge_targets
`

// kubernetesTopologyCurrentEpochCTE recomputes the bridge-target epoch once per
// reopen pass, positionally named like kubernetesCorrelationCurrentEpochCTE.
var kubernetesTopologyCurrentEpochCTE = `, current_epoch(cnt, max_observed, fingerprint) AS MATERIALIZED (
  ` + probeKubernetesTopologyReopenEpochQuery + `
)
`

// listKubernetesTopologyReopenCandidatesQuery is the bridge-epoch-gated reopen
// listing for kubernetes_topology_materialization (#12231).
var listKubernetesTopologyReopenCandidatesQuery = epochReopenCandidatesQuery(
	kubernetesTopologyCurrentEpochCTE, reducercontract.KubernetesTopologyMaterializationLogicVersion,
)

// recordKubernetesTopologyReopenEpochQuery is the claim-fenced bridge epoch
// upsert for kubernetes_topology_materialization; same parameters as
// recordContainerIdentityReopenEpochQuery.
var recordKubernetesTopologyReopenEpochQuery = recordEpochReopenQuery("kubernetes_topology_materialization")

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
	var probed identityEpoch
	if s.lsnReader != nil && !s.impactStaticSnapshot {
		minLSN, err := resolveCurrentPrimaryWALMinLSN(ctx, s.database)
		if err != nil {
			return reducercontract.KubernetesTopologyReopenEpoch{}, fmt.Errorf("probe kubernetes topology epoch: %w", err)
		}
		err = s.lsnReader.ReadAtOrAfterLSN(ctx, minLSN, func(attemptCtx context.Context, queryer db.Queryer) error {
			attempt, probeErr := queryEpochWithQuery(attemptCtx, queryer, probeKubernetesTopologyReopenEpochQuery)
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
		probed, err = queryEpochWithQuery(ctx, s.database, probeKubernetesTopologyReopenEpochQuery)
		if err != nil {
			return reducercontract.KubernetesTopologyReopenEpoch{}, err
		}
	}
	epoch := reducercontract.KubernetesTopologyReopenEpoch{
		EpochCount:       int64(probed.count),
		EpochFingerprint: probed.activeFingerprint,
	}
	if !probed.maxObservedAt.IsZero() {
		at := probed.maxObservedAt.UTC()
		epoch.EpochMaxObservedAt = &at
	}
	return epoch, nil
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
	result, err := s.database.ExecContext(ctx, recordKubernetesTopologyReopenEpochQuery,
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
