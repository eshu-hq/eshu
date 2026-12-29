// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"context"
	"fmt"
	"strings"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// ListActiveContainerImageIdentityWarningsQuery loads active OCI registry
// incompleteness warning facts via keyset pagination over
// fact_records_active_oci_warning_idx.
const ListActiveContainerImageIdentityWarningsQuery = `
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

// ListActiveContainerImageIdentityWarnings loads active OCI registry
// incompleteness declarations that can hold identity retirement.
func ListActiveContainerImageIdentityWarnings(
	ctx context.Context,
	env Env,
) ([]facts.Envelope, error) {
	if env.DB == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	return ListActiveKeysetFactPages(
		ctx,
		env.DB,
		ListActiveContainerImageIdentityWarningsQuery,
		"list active container image identity warnings",
	)
}

// KubernetesCorrelationOCIFactFilterSQL is the verbatim OCI arm of
// IdentityFactFilterSQL consumed by kubernetes_correlation_materialization.
const KubernetesCorrelationOCIFactFilterSQL = `(
      fact.fact_kind IN ('oci_registry.image_tag_observation', 'oci_registry.image_manifest', 'oci_registry.image_index')
      AND fact.source_system = 'oci_registry'
    )`

// ListActiveKubernetesCorrelationOCISourceFactsQuery streams active OCI source
// rows in global (observed_at, fact_id) order over
// fact_records_identity_epoch_scope_gen_idx (#13184).
var ListActiveKubernetesCorrelationOCISourceFactsQuery = strings.Replace(
	ListActiveContainerImageIdentityFactsQuery, IdentityFactFilterSQL, KubernetesCorrelationOCIFactFilterSQL, 1,
)

// ProbeKubernetesCorrelationOCIEpochQuery is ProbeIdentityEpochQuery narrowed
// to the OCI arm only so non-OCI churn never moves the correlation epoch.
var ProbeKubernetesCorrelationOCIEpochQuery = strings.Replace(
	ProbeIdentityEpochQuery, IdentityFactFilterSQL, KubernetesCorrelationOCIFactFilterSQL, 1,
)

// ListActiveKubernetesCorrelationOCISourceFacts loads active OCI tag, manifest,
// and index facts plus the OCI epoch of that exact set. When useSnapshot is
// true, both the stream and the probe share one read-only repeatable-read
// snapshot (or LSN-fenced standby reader).
func ListActiveKubernetesCorrelationOCISourceFacts(
	ctx context.Context,
	env Env,
	useSnapshot bool,
) ([]facts.Envelope, reducercontract.KubernetesCorrelationReopenEpoch, error) {
	if env.DB == nil {
		return nil, reducercontract.KubernetesCorrelationReopenEpoch{}, fmt.Errorf("fact store database is required")
	}
	var loaded []facts.Envelope
	var probed Epoch
	load := func(attemptCtx context.Context, queryer db.Queryer) error {
		attemptLoaded, err := ListActiveStreamingFactRows(
			attemptCtx, queryer, ListActiveKubernetesCorrelationOCISourceFactsQuery,
			"list active kubernetes correlation oci source facts",
		)
		if err != nil {
			return err
		}
		attemptEpoch, err := QueryEpochWithQuery(attemptCtx, queryer, ProbeKubernetesCorrelationOCIEpochQuery)
		if err != nil {
			return err
		}
		loaded, probed = attemptLoaded, attemptEpoch
		return nil
	}
	var err error
	if useSnapshot {
		err = pgshared.WithLSNFencedOrRepeatableRead(ctx, env.DB, env.activeLSNReader(),
			func(lsnCtx context.Context) (string, error) {
				return pgshared.ResolveCurrentPrimaryWALMinLSN(lsnCtx, env.DB)
			},
			load,
		)
	} else {
		err = load(ctx, env.DB)
	}
	if err != nil {
		return nil, reducercontract.KubernetesCorrelationReopenEpoch{}, err
	}
	epoch := reducercontract.KubernetesCorrelationReopenEpoch{
		EpochCount:       int64(probed.Count),
		EpochFingerprint: probed.ActiveFingerprint,
	}
	if !probed.MaxObservedAt.IsZero() {
		at := probed.MaxObservedAt.UTC()
		epoch.EpochMaxObservedAt = &at
	}
	return loaded, epoch, nil
}
