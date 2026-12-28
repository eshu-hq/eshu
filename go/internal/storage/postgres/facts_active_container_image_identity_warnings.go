// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const listActiveContainerImageIdentityWarningsQuery = `
SELECT
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    fact.fact_kind,
    fact.stable_fact_key,
    fact.schema_version,
    fact.collector_kind,
    fact.fencing_token,
    fact.source_confidence,
    fact.source_system,
    fact.source_fact_key,
    COALESCE(fact.source_uri, ''),
    COALESCE(fact.source_record_id, ''),
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.fact_kind = 'oci_registry.warning'
  AND fact.source_system = 'oci_registry'
  AND fact.is_tombstone = FALSE
  AND (fact.domain_family = 'kubernetes_runtime' OR fact.domain_family IS NULL)
  AND generation.status = 'active'
  AND (
    $1::timestamptz IS NULL
    OR (fact.observed_at, fact.fact_id) > ($1::timestamptz, $2::text)
  )
ORDER BY fact.observed_at ASC, fact.fact_id ASC
LIMIT $3
`

// ListActiveContainerImageIdentityWarnings loads the active OCI registry
// incompleteness declarations that can hold identity retirement. It remains
// separate from the cached identity-evidence loader so warning churn does not
// invalidate or enlarge the shared evidence cache.
func (s *FactStore) ListActiveContainerImageIdentityWarnings(
	ctx context.Context,
) ([]facts.Envelope, error) {
	if s.database == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	return listActiveKeysetFactPages(
		ctx,
		s.database,
		listActiveContainerImageIdentityWarningsQuery,
		"list active container image identity warnings",
	)
}

// kubernetesCorrelationOCIFactFilterSQL is the OCI arm of identityFactFilterSQL,
// verbatim: the whole of the identity set kubernetes_correlation_materialization
// consumes (#12231). Because it is a disjunct of the
// fact_records_identity_epoch_idx_v2 and _scope_gen_idx predicates, the
// planner can prove both partial indexes apply. TestKubernetesCorrelationOCI*
// locks that the text stays a substring of identityFactFilterSQL.
const kubernetesCorrelationOCIFactFilterSQL = `(
      fact.fact_kind IN ('oci_registry.image_tag_observation', 'oci_registry.image_manifest', 'oci_registry.image_index')
      AND fact.source_system = 'oci_registry'
    )`

// listActiveKubernetesCorrelationOCISourceFactsQuery streams the active OCI
// source rows in global (observed_at, fact_id) order. It is
// listActiveContainerImageIdentityFactsQuery with the OCI arm in place of the
// 7-arm filter, so it keeps that query's active-generation JOIN over
// fact_records_identity_epoch_scope_gen_idx (#13184).
var listActiveKubernetesCorrelationOCISourceFactsQuery = strings.Replace(
	listActiveContainerImageIdentityFactsQuery, identityFactFilterSQL, kubernetesCorrelationOCIFactFilterSQL, 1,
)

// probeKubernetesCorrelationOCIEpochQuery is probeIdentityEpochQuery over the
// OCI arm only: the epoch moves when an OCI registry scope activates,
// supersedes, or drops a generation, and never on git or cloud identity churn.
// An OCI scope activates only after its projector Ack wrote the scope's
// OciImageManifest and OciImageIndex nodes, so a moved epoch also covers the
// arrival of the source nodes RUNS_IMAGE MATCHes.
var probeKubernetesCorrelationOCIEpochQuery = strings.Replace(
	probeIdentityEpochQuery, identityFactFilterSQL, kubernetesCorrelationOCIFactFilterSQL, 1,
)

// kubernetesCorrelationCurrentEpochCTE recomputes the OCI epoch once per reopen
// pass, positionally named like containerIdentityCurrentEpochCTE.
var kubernetesCorrelationCurrentEpochCTE = `, current_epoch(cnt, max_observed, fingerprint) AS MATERIALIZED (
  ` + probeKubernetesCorrelationOCIEpochQuery + `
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

// ListActiveKubernetesCorrelationOCISourceFacts loads the active OCI tag,
// manifest, and index facts that live-workload RUNS_IMAGE decisions resolve
// against, plus the OCI epoch of exactly that set (#12231). It deliberately
// bypasses the 7-arm IdentityEpochCache: that cache revalidates against an
// epoch every git, AWS, Azure, and GCP image-reference commit moves, so under
// ingestion churn its callers fail identity_epoch_unstable although no OCI row
// changed. The single streaming read and the epoch probe instead run inside
// one read-only repeatable-read snapshot (or the LSN-fenced standby reader),
// so concurrent generation commits cannot tear the set, and the epoch the
// reopen gate later compares is the one this read saw (#13184). A database
// without snapshot support (unit-test doubles) streams and probes directly.
func (s *FactStore) ListActiveKubernetesCorrelationOCISourceFacts(
	ctx context.Context,
) ([]facts.Envelope, reducercontract.KubernetesCorrelationReopenEpoch, error) {
	if s.database == nil {
		return nil, reducercontract.KubernetesCorrelationReopenEpoch{}, fmt.Errorf("fact store database is required")
	}
	var loaded []facts.Envelope
	var probed identityEpoch
	load := func(attemptCtx context.Context, queryer db.Queryer) error {
		attemptLoaded, err := listActiveStreamingFactRows(
			attemptCtx, queryer, listActiveKubernetesCorrelationOCISourceFactsQuery,
			"list active kubernetes correlation oci source facts",
		)
		if err != nil {
			return err
		}
		attemptEpoch, err := queryEpochWithQuery(attemptCtx, queryer, probeKubernetesCorrelationOCIEpochQuery)
		if err != nil {
			return err
		}
		loaded, probed = attemptLoaded, attemptEpoch
		return nil
	}
	var err error
	if s.supportsIdentityReadSnapshot() {
		err = withLSNFencedOrRepeatableRead(ctx, s.database, s.activeIdentityLSNReader(),
			func(lsnCtx context.Context) (string, error) {
				return resolveCurrentPrimaryWALMinLSN(lsnCtx, s.database)
			},
			load,
		)
	} else {
		err = load(ctx, s.database)
	}
	if err != nil {
		return nil, reducercontract.KubernetesCorrelationReopenEpoch{}, err
	}
	epoch := reducercontract.KubernetesCorrelationReopenEpoch{
		EpochCount:       int64(probed.count),
		EpochFingerprint: probed.activeFingerprint,
	}
	if !probed.maxObservedAt.IsZero() {
		at := probed.maxObservedAt.UTC()
		epoch.EpochMaxObservedAt = &at
	}
	return loaded, epoch, nil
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

// listActiveStreamingFactRows streams a parameter-free fact query that
// returns its full set in (observed_at, fact_id) order in one statement
// (#13184). Callers bind queryer to a single read snapshot when one is
// available, so the streamed set cannot tear across generation commits.
func listActiveStreamingFactRows(
	ctx context.Context,
	queryer db.Queryer,
	query string,
	label string,
) ([]facts.Envelope, error) {
	rows, err := queryer.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", label, err)
	}
	defer func() { _ = rows.Close() }()

	var loaded []facts.Envelope
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("%s: %w", label, scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", label, err)
	}
	return loaded, nil
}

// listActiveKeysetFactPages pages a fact query whose $1/$2 bind an
// (observed_at, fact_id) keyset cursor and $3 the page size.
func listActiveKeysetFactPages(
	ctx context.Context,
	queryer db.Queryer,
	query string,
	label string,
) ([]facts.Envelope, error) {
	var loaded []facts.Envelope
	var cursor any
	var cursorFactID string
	for {
		page, err := listActiveKeysetFactPage(ctx, queryer, query, label, cursor, cursorFactID)
		if err != nil {
			return nil, err
		}
		loaded = append(loaded, page...)
		if len(page) < listFactsByKindPageSize {
			return loaded, nil
		}
		last := page[len(page)-1]
		cursor = last.ObservedAt.UTC()
		cursorFactID = last.FactID
	}
}

func listActiveKeysetFactPage(
	ctx context.Context,
	queryer db.Queryer,
	query string,
	label string,
	cursor any,
	cursorFactID string,
) ([]facts.Envelope, error) {
	rows, err := queryer.QueryContext(ctx, query, cursor, cursorFactID, listFactsByKindPageSize)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", label, err)
	}
	defer func() { _ = rows.Close() }()

	loaded := make([]facts.Envelope, 0, listFactsByKindPageSize)
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("%s: %w", label, scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", label, err)
	}
	return loaded, nil
}
