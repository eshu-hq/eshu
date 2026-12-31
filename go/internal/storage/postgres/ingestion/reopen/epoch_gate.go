// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reopen

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// containerIdentityCurrentEpochCTE recomputes the identity epoch once per
// reopen pass. ProbeIdentityEpochQuery returns exactly one row; the CTE
// header names its columns positionally so the listing never depends on the
// probe's inner aliases.
const containerIdentityCurrentEpochCTE = `, current_epoch(cnt, max_observed, fingerprint) AS MATERIALIZED (
  ` + activefacts.ProbeIdentityEpochQuery + `
)
`

// ListContainerIdentityReopenCandidatesQuery is
// ListSucceededReducerWorkItemsByDomainQuery for container_image_identity
// with the changed-evidence verdict: the same replay floor,
// failed-generation exclusion, $1 domain line, stage marker, and order,
// plus one input_changed column. The caller re-opens the rows whose
// input_changed is true and counts the rest as skipped_unchanged.
var ListContainerIdentityReopenCandidatesQuery = EpochReopenCandidatesQuery(
	containerIdentityCurrentEpochCTE, reducercontract.ContainerImageIdentityLogicVersion,
)

// RecordContainerIdentityReopenEpochQuery stores the identity epoch of a
// container_image_identity run that is about to succeed. The claimant CTE
// fences it on the exact claim, the same predicate the claim-fenced
// resolution activation uses (work_item_id, last_attempt_at, live
// claim_until), and locks that one work-item row FOR NO KEY UPDATE so a
// concurrent reclaim waits or, if it already committed, drops the row on
// the recheck. The upsert keeps the newest claim: a row recorded by a
// later claim is never replaced by an earlier one. Zero rows affected
// means the claim no longer holds the item.
//
// $1 work_item_id, $2 claimed_at (the claim's last_attempt_at), $3
// epoch_count, $4 epoch_max_observed_at (NULL on an empty set), $5
// epoch_fingerprint, $6 logic_version.
var RecordContainerIdentityReopenEpochQuery = RecordEpochReopenQuery("container_image_identity")

// kubernetesCorrelationCurrentEpochCTE recomputes the OCI epoch once per reopen
// pass, positionally named like containerIdentityCurrentEpochCTE.
var kubernetesCorrelationCurrentEpochCTE = `, current_epoch(cnt, max_observed, fingerprint) AS MATERIALIZED (
  ` + activefacts.ProbeKubernetesCorrelationOCIEpochQuery + `
)
`

// ListKubernetesCorrelationReopenCandidatesQuery is the OCI-epoch-gated reopen
// listing for kubernetes_correlation_materialization (#12231).
var ListKubernetesCorrelationReopenCandidatesQuery = EpochReopenCandidatesQuery(
	kubernetesCorrelationCurrentEpochCTE, reducercontract.KubernetesCorrelationMaterializationLogicVersion,
)

// RecordKubernetesCorrelationReopenEpochQuery is the claim-fenced OCI epoch
// upsert for kubernetes_correlation_materialization; same parameters as
// RecordContainerIdentityReopenEpochQuery.
var RecordKubernetesCorrelationReopenEpochQuery = RecordEpochReopenQuery("kubernetes_correlation_materialization")

// kubernetesTopologyCurrentEpochCTE recomputes the bridge-target epoch once per
// reopen pass, positionally named like kubernetesCorrelationCurrentEpochCTE.
var kubernetesTopologyCurrentEpochCTE = `, current_epoch(cnt, max_observed, fingerprint) AS MATERIALIZED (
  ` + pgshared.ProbeKubernetesTopologyReopenEpochQuery + `
)
`

// KubernetesTopologyCurrentEpochCTE is exported for tests pinning epoch query structure.
var KubernetesTopologyCurrentEpochCTE = kubernetesTopologyCurrentEpochCTE

// ListKubernetesTopologyReopenCandidatesQuery is the bridge-epoch-gated reopen
// listing for kubernetes_topology_materialization (#12231).
var ListKubernetesTopologyReopenCandidatesQuery = EpochReopenCandidatesQuery(
	kubernetesTopologyCurrentEpochCTE, reducercontract.KubernetesTopologyMaterializationLogicVersion,
)

// RecordKubernetesTopologyReopenEpochQuery is the claim-fenced bridge epoch
// upsert for kubernetes_topology_materialization; same parameters as
// RecordContainerIdentityReopenEpochQuery.
var RecordKubernetesTopologyReopenEpochQuery = RecordEpochReopenQuery("kubernetes_topology_materialization")

// EpochReopenCandidatesQuery builds an epoch-gated reopen listing (#10878):
// an item re-opens when its container_identity_reopen_epochs row is missing,
// was taken under another logic version, or differs from the epoch the
// currentEpochCTE recomputes once per pass. All epoch-gated domains share
// this one shape and the table, which is keyed by work_item_id alone.
func EpochReopenCandidatesQuery(currentEpochCTE string, logicVersion int) string {
	return backfill.ScopeReplayFloorCTE +
		currentEpochCTE +
		`SELECT work.work_item_id,
       (epoch.work_item_id IS NULL
        OR epoch.logic_version IS DISTINCT FROM ` +
		strconv.Itoa(logicVersion) + `
        OR epoch.epoch_count IS DISTINCT FROM current_epoch.cnt
        OR epoch.epoch_max_observed_at IS DISTINCT FROM current_epoch.max_observed
        OR epoch.epoch_fingerprint IS DISTINCT FROM current_epoch.fingerprint) AS input_changed
` +
		backfill.ScopeReplayFloorJoins +
		`CROSS JOIN current_epoch
LEFT JOIN container_identity_reopen_epochs AS epoch
  ON epoch.work_item_id = work.work_item_id
` +
		backfill.ScopeReplayFloorStage +
		`  AND work.domain = $1
` +
		backfill.ScopeReplayFloorBound
}

// RecordEpochReopenQuery builds the claim-fenced epoch upsert for one
// epoch-gated domain; the domain is a fixed literal so the claimant CTE can
// never fence on another domain's item.
func RecordEpochReopenQuery(domain string) string {
	return `
WITH claimant AS MATERIALIZED (
    SELECT work_item_id
    FROM fact_work_items
    WHERE work_item_id = $1
      AND stage = 'reducer'
      AND domain = '` + domain + `'
      AND status IN ('claimed', 'running')
      AND last_attempt_at = $2
      AND claim_until > clock_timestamp()
    FOR NO KEY UPDATE
)
INSERT INTO container_identity_reopen_epochs (
    work_item_id, epoch_count, epoch_max_observed_at, epoch_fingerprint,
    logic_version, claimed_at, recorded_at
)
SELECT claimant.work_item_id, $3, $4, $5, $6, $2, clock_timestamp()
FROM claimant
ON CONFLICT (work_item_id) DO UPDATE
SET epoch_count = EXCLUDED.epoch_count,
    epoch_max_observed_at = EXCLUDED.epoch_max_observed_at,
    epoch_fingerprint = EXCLUDED.epoch_fingerprint,
    logic_version = EXCLUDED.logic_version,
    claimed_at = EXCLUDED.claimed_at,
    recorded_at = EXCLUDED.recorded_at
WHERE container_identity_reopen_epochs.claimed_at <= EXCLUDED.claimed_at
`
}

// ListContainerIdentityReopenCandidates runs the changed-evidence listing for
// container_image_identity.
func ListContainerIdentityReopenCandidates(
	ctx context.Context,
	queryer db.Queryer,
	domain string,
) ([]string, int, error) {
	return ListEpochReopenCandidates(ctx, queryer, ListContainerIdentityReopenCandidatesQuery, domain)
}

// ListEpochReopenCandidates runs one epoch-gated listing built by
// EpochReopenCandidatesQuery and splits its rows into the items to re-open
// and the count left succeeded.
func ListEpochReopenCandidates(
	ctx context.Context,
	queryer db.Queryer,
	query string,
	domain string,
) ([]string, int, error) {
	rows, err := queryer.QueryContext(ctx, query, domain)
	if err != nil {
		return nil, 0, fmt.Errorf("list %s reopen candidates: %w", domain, err)
	}
	defer func() { _ = rows.Close() }()
	reopen := make([]string, 0)
	skipped := 0
	for rows.Next() {
		var workItemID string
		var inputChanged bool
		if err := rows.Scan(&workItemID, &inputChanged); err != nil {
			return nil, 0, fmt.Errorf("scan %s reopen candidate: %w", domain, err)
		}
		if strings.TrimSpace(workItemID) == "" {
			continue
		}
		if !inputChanged {
			skipped++
			continue
		}
		reopen = append(reopen, workItemID)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list %s reopen candidates: %w", domain, err)
	}
	return reopen, skipped, nil
}
