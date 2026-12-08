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

// listActiveKubernetesCorrelationOCISourceFactsQuery pages the active OCI
// source rows in (observed_at, fact_id) keyset order. It is
// listActiveContainerImageIdentityFactsQuery with the OCI arm in place of the
// 7-arm filter, so it keeps that query's ordered idx_v2 scan and its "OR FALSE"
// hashed-SubPlan active-generation filter.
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
// changed. Every page and the epoch probe instead run inside one read-only
// repeatable-read snapshot (or the LSN-fenced standby reader), so concurrent
// generation commits cannot tear the set, and the epoch the reopen gate later
// compares is the one this read saw. A database without snapshot support
// (unit-test doubles) reads pages and probes directly.
func (s *FactStore) ListActiveKubernetesCorrelationOCISourceFacts(
	ctx context.Context,
) ([]facts.Envelope, reducercontract.KubernetesCorrelationReopenEpoch, error) {
	if s.database == nil {
		return nil, reducercontract.KubernetesCorrelationReopenEpoch{}, fmt.Errorf("fact store database is required")
	}
	var loaded []facts.Envelope
	var probed identityEpoch
	load := func(attemptCtx context.Context, queryer db.Queryer) error {
		attemptLoaded, err := listActiveKeysetFactPages(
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
