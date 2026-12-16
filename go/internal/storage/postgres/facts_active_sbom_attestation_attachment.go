// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// sbomAttestationAttachmentFactKinds lists the nine active fact kinds read by
// listActiveSBOMAttestationAttachmentFactsQuery. Contract tests pin every
// registered producer of these kinds in specs/fact-kind-registry-contracts.d
// to sbomAttestationAttachmentCollectorKinds (#12901).
var sbomAttestationAttachmentFactKinds = []string{
	"oci_registry.image_referrer",
	"sbom.document",
	"sbom.component",
	"sbom.dependency_relationship",
	"sbom.external_reference",
	"attestation.statement",
	"attestation.signature_verification",
	"attestation.slsa_provenance",
	"sbom.warning",
}

// sbomAttestationAttachmentCollectorKinds lists the scope collector_kind values
// eligible to hold sbomAttestationAttachmentFactKinds rows.
var sbomAttestationAttachmentCollectorKinds = []string{
	"sbom_attestation",
	"oci_registry",
	"scanner_worker",
	"synthetic",
}

// listActiveSBOMAttestationAttachmentFactsQuery loads active SBOM, attestation,
// and OCI referrer facts matching any digest/document/statement key in $1
// (#12901). eligible_scopes restricts the scan to active generations of the
// collector kinds registered to emit these nine fact kinds. Inside legacy_facts,
// CROSS JOIN unnest(...) + JOIN LATERAL (... OFFSET 0) prevents subquery
// pull-up from dropping the fact_kind probe, and bounding fact_kind with
// >= / <= plus ORDER BY fact.fact_kind ASC, fact.observed_at DESC preserves
// fact_kind in the subquery pathkeys so PostgreSQL deterministically selects
// fact_records_scope_generation_idx (scope_id, generation_id, fact_kind,
// observed_at DESC) rather than tie-breaking onto
// fact_records_scope_generation_keyset_idx when single-scope estimates clamp
// to one row.
const listActiveSBOMAttestationAttachmentFactsQuery = `
WITH eligible_scopes AS MATERIALIZED (
    SELECT
        scope.scope_id,
        scope.active_generation_id AS generation_id
    FROM ingestion_scopes AS scope
    JOIN scope_generations AS generation
      ON generation.scope_id = scope.scope_id
     AND generation.generation_id = scope.active_generation_id
    WHERE generation.status = 'active'
      AND scope.collector_kind IN (
          'sbom_attestation',
          'oci_registry',
          'scanner_worker',
          'synthetic'
      )
),
legacy_facts AS MATERIALIZED (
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
    COALESCE(fact.source_uri, '') AS source_uri,
    COALESCE(fact.source_record_id, '') AS source_record_id,
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM eligible_scopes AS scope
CROSS JOIN unnest(ARRAY[
    'oci_registry.image_referrer',
    'sbom.document',
    'sbom.component',
    'sbom.dependency_relationship',
    'sbom.external_reference',
    'attestation.statement',
    'attestation.signature_verification',
    'attestation.slsa_provenance',
    'sbom.warning'
]::text[]) AS kind(fact_kind)
JOIN LATERAL (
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
        fact.source_uri,
        fact.source_record_id,
        fact.observed_at,
        fact.is_tombstone,
        fact.payload
    FROM fact_records AS fact
    WHERE fact.scope_id = scope.scope_id
      AND fact.generation_id = scope.generation_id
      AND fact.fact_kind >= kind.fact_kind
      AND fact.fact_kind <= kind.fact_kind
      AND fact.is_tombstone = FALSE
      AND (
          fact.payload->>'subject_digest' = ANY($1::text[])
          OR fact.payload->>'digest' = ANY($1::text[])
          OR fact.payload->>'referrer_digest' = ANY($1::text[])
          OR fact.payload->>'document_digest' = ANY($1::text[])
          OR fact.payload->>'document_id' = ANY($1::text[])
          OR fact.payload->>'statement_digest' = ANY($1::text[])
          OR fact.payload->>'payload_digest' = ANY($1::text[])
          OR fact.payload->>'statement_id' = ANY($1::text[])
      )
    ORDER BY fact.fact_kind ASC, fact.observed_at DESC
    OFFSET 0
) AS fact ON TRUE
)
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
    fact.source_uri,
    fact.source_record_id,
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM legacy_facts AS fact
WHERE ($2 = '' OR convert_to(fact.fact_id, 'UTF8') > convert_to($2, 'UTF8'))
ORDER BY convert_to(fact.fact_id, 'UTF8') ASC
LIMIT $3
`

// ListActiveSBOMAttestationAttachmentFacts loads active document, referrer, and
// image identity rows for digest or document keys observed in one SBOM/attestation
// generation.
func (s FactStore) ListActiveSBOMAttestationAttachmentFacts(
	ctx context.Context,
	digests []string,
) ([]facts.Envelope, error) {
	if s.database == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	digests = cleanStringFilterValues(digests)
	if len(digests) == 0 {
		return nil, nil
	}

	var loaded []facts.Envelope
	err := withReadOnlyRepeatableRead(ctx, s.database, func(queryer db.Queryer) error {
		query, err := s.protectedImpactStaticFactSQL(listActiveSBOMAttestationAttachmentFactsQuery)
		if err != nil {
			return err
		}
		var legacyFacts []facts.Envelope
		var cursorFactID string
		for {
			page, loadErr := listActiveSBOMAttestationAttachmentFactsPage(
				ctx, queryer, query, digests, cursorFactID,
			)
			if loadErr != nil {
				return loadErr
			}
			legacyFacts = append(legacyFacts, page...)
			if len(page) < listFactsByKindPageSize {
				break
			}
			cursorFactID = page[len(page)-1].FactID
		}
		identityFacts, loadErr := listCurrentContainerImageIdentitySupportFactsFrom(
			ctx,
			queryer,
			containerImageIdentitySupportFactFilter{digests: digests},
		)
		if loadErr != nil {
			return fmt.Errorf("list active sbom attestation attachment identity facts: %w", loadErr)
		}
		loaded, loadErr = combineDistinctFactStreams(legacyFacts, identityFacts)
		return loadErr
	})
	if err != nil {
		return nil, fmt.Errorf("list active sbom attestation attachment facts: %w", err)
	}
	return loaded, nil
}

func listActiveSBOMAttestationAttachmentFactsPage(
	ctx context.Context,
	queryer db.Queryer,
	query string,
	digests []string,
	cursorFactID string,
) ([]facts.Envelope, error) {
	rows, err := queryer.QueryContext(
		ctx,
		query,
		digests,
		cursorFactID,
		listFactsByKindPageSize,
	)
	if err != nil {
		return nil, fmt.Errorf("list active sbom attestation attachment facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	loaded := make([]facts.Envelope, 0, len(digests))
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("list active sbom attestation attachment facts: %w", scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list active sbom attestation attachment facts: %w", err)
	}
	return loaded, nil
}
