// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	tfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const defaultCrossStackLookupLimit = 500

const (
	// crossStackARNProbeSQL mirrors migration 180's partial ARN index lateral
	// probe without filtering mode='managed', so both mode='data' lookups and
	// module-prefixed managed resources are surfaced in one indexed pass.
	crossStackARNProbeSQL = `
WITH requested_arns AS MATERIALIZED (
    SELECT DISTINCT btrim(arn) AS arn
    FROM unnest($1::text[]) AS t(arn)
    WHERE btrim(arn) <> ''
),
arn_matches AS MATERIALIZED (
    SELECT
        fact.fact_id,
        fact.scope_id,
        fact.generation_id,
        fact.payload
    FROM requested_arns AS aws_arn
    CROSS JOIN LATERAL (
        SELECT
            fact.fact_id,
            fact.scope_id,
            fact.generation_id,
            fact.payload
        FROM fact_records AS fact
        WHERE fact.fact_kind = 'terraform_state_resource'
          AND btrim(COALESCE(fact.payload->'attributes'->>'arn', '')) <> ''
          AND fact.payload->'attributes'->>'arn' = aws_arn.arn
        OFFSET 0
    ) AS fact
)
SELECT
    fact.scope_id,
    fact.generation_id,
    fact.payload
FROM arn_matches AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.scope_kind = 'state_snapshot'
 AND scope.active_generation_id IS NOT NULL
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE generation.status = 'active'
ORDER BY fact.scope_id ASC, fact.fact_id ASC
LIMIT $2
`

	crossStackIDAndAnchorSQL = `
WITH active_state_scopes AS MATERIALIZED (
    SELECT scope.scope_id, scope.active_generation_id AS generation_id
    FROM ingestion_scopes AS scope
    JOIN scope_generations AS generation
      ON generation.scope_id = scope.scope_id
     AND generation.generation_id = scope.active_generation_id
    WHERE scope.scope_kind = 'state_snapshot'
      AND scope.active_generation_id IS NOT NULL
      AND generation.status = 'active'
)
SELECT
    fact.scope_id,
    fact.generation_id,
    fact.payload
FROM active_state_scopes AS active
JOIN fact_records AS fact
  ON fact.scope_id = active.scope_id
 AND fact.generation_id = active.generation_id
 AND fact.fact_kind = 'terraform_state_resource'
 AND fact.is_tombstone = FALSE
WHERE COALESCE(fact.payload->>'type', '') <> 'terraform_remote_state'
  AND (
      (COALESCE(array_length($1::text[], 1), 0) > 0 AND (
          btrim(COALESCE(fact.payload->'attributes'->>'id', '')) = ANY($1::text[])
          OR btrim(COALESCE(fact.payload->'attributes'->>'name', '')) = ANY($1::text[])
      ))
      OR (COALESCE(array_length($2::text[], 1), 0) > 0 AND EXISTS (
          SELECT 1
          FROM jsonb_array_elements(
              CASE
                  WHEN jsonb_typeof(fact.payload->'correlation_anchors') = 'array'
                  THEN fact.payload->'correlation_anchors'
                  ELSE '[]'::jsonb
              END
          ) AS anchor
          WHERE anchor->>'anchor_kind' IN ('arn', 'id', 'name')
            AND anchor->>'value_hash' = ANY($2::text[])
      ))
  )
ORDER BY fact.scope_id ASC, fact.fact_id ASC
LIMIT $3
`

	crossStackTagStateResourcesSQL = `
WITH active_state_scopes AS MATERIALIZED (
    SELECT scope.scope_id, scope.active_generation_id AS generation_id
    FROM ingestion_scopes AS scope
    JOIN scope_generations AS generation
      ON generation.scope_id = scope.scope_id
     AND generation.generation_id = scope.active_generation_id
    WHERE scope.scope_kind = 'state_snapshot'
      AND scope.active_generation_id IS NOT NULL
      AND generation.status = 'active'
)
SELECT
    fact.scope_id,
    fact.generation_id,
    fact.payload
FROM active_state_scopes AS active
JOIN fact_records AS fact
  ON fact.scope_id = active.scope_id
 AND fact.generation_id = active.generation_id
 AND fact.fact_kind = 'terraform_state_resource'
 AND fact.is_tombstone = FALSE
WHERE COALESCE(fact.payload->>'mode', '') = 'managed'
  AND lower(btrim(COALESCE(fact.payload->>'type', ''))) = ANY($1::text[])
ORDER BY fact.scope_id ASC, fact.fact_id ASC
LIMIT $2
`

	crossStackTagObservationsSQL = `
WITH requested_generations AS MATERIALIZED (
    SELECT g.scope_id, g.generation_id
    FROM unnest($1::text[], $2::text[]) AS g(scope_id, generation_id)
)
SELECT
    fact.scope_id,
    fact.generation_id,
    fact.payload
FROM requested_generations AS req
JOIN fact_records AS fact
  ON fact.scope_id = req.scope_id
 AND fact.generation_id = req.generation_id
 AND fact.fact_kind = 'terraform_state_tag_observation'
 AND fact.is_tombstone = FALSE
ORDER BY fact.scope_id ASC, fact.fact_id ASC
`

	crossStackRemoteStateSQL = `
SELECT
    fact.scope_id,
    fact.generation_id,
    fact.payload
FROM ingestion_scopes AS scope
JOIN scope_generations AS generation
  ON generation.scope_id = scope.scope_id
 AND generation.generation_id = scope.active_generation_id
JOIN fact_records AS fact
  ON fact.scope_id = scope.scope_id
 AND fact.generation_id = scope.active_generation_id
 AND fact.fact_kind = 'terraform_state_resource'
 AND fact.is_tombstone = FALSE
WHERE scope.scope_id = ANY($1::text[])
  AND scope.scope_kind = 'state_snapshot'
  AND scope.active_generation_id IS NOT NULL
  AND generation.status = 'active'
  AND COALESCE(fact.payload->>'mode', '') = 'data'
  AND COALESCE(fact.payload->>'type', '') = 'terraform_remote_state'
ORDER BY fact.scope_id ASC, fact.fact_id ASC
`
)

// CrossStackStore queries Postgres active Terraform state generations and config
// commits to supply Phase 2 cross-stack and tag-correlation evidence.
type CrossStackStore struct {
	DB              db.Queryer
	DriftLoader     PostgresDriftEvidenceLoader
	BackendResolver *tfstatebackend.Resolver
	Limit           int
}

// NewCrossStackStore constructs a bounded CrossStackStore backed by database.
func NewCrossStackStore(database db.Queryer) CrossStackStore {
	return CrossStackStore{
		DB:              database,
		DriftLoader:     PostgresDriftEvidenceLoader{DB: database},
		BackendResolver: tfstatebackend.NewResolver(PostgresTerraformBackendQuery{DB: database}),
		Limit:           defaultCrossStackLookupLimit,
	}
}

type stateCorrelationAnchorJSON struct {
	AnchorKind string `json:"anchor_kind"`
	ValueHash  string `json:"value_hash"`
}

type stateAttributesJSON struct {
	ARN     string         `json:"arn"`
	ID      string         `json:"id"`
	Name    string         `json:"name"`
	Backend string         `json:"backend"`
	Config  map[string]any `json:"config"`
	Outputs map[string]any `json:"outputs"`
	Tags    map[string]any `json:"tags"`
	TagsAll map[string]any `json:"tags_all"`
}

type stateResourcePayloadJSON struct {
	Mode               string                       `json:"mode"`
	Type               string                       `json:"type"`
	Address            string                       `json:"address"`
	Module             string                       `json:"module"`
	Lineage            string                       `json:"lineage"`
	UID                string                       `json:"uid"`
	Attributes         stateAttributesJSON          `json:"attributes"`
	CorrelationAnchors []stateCorrelationAnchorJSON `json:"correlation_anchors"`
}

type tagObservationPayloadJSON struct {
	ResourceAddress string `json:"resource_address"`
	TagKey          string `json:"tag_key"`
	TagValue        any    `json:"tag_value"`
}

type rawStateFactRow struct {
	ScopeID      string
	GenerationID string
	Decoded      stateResourcePayloadJSON
}

// LoadCrossStackEvidence implements tfstatecloud.CrossStackLookup.
func (s CrossStackStore) LoadCrossStackEvidence(
	ctx context.Context,
	query tfstatecloud.CrossStackQuery,
) (tfstatecloud.CrossStackEvidence, error) {
	if s.DB == nil {
		return tfstatecloud.CrossStackEvidence{}, fmt.Errorf("tfstate cross-stack store DB is required")
	}
	limit := s.Limit
	if limit <= 0 {
		limit = defaultCrossStackLookupLimit
	}

	evidence := tfstatecloud.CrossStackEvidence{
		ExternalModulesByStateScope: make(map[string]map[string]tfstatecloud.ExternalModuleCallMeta),
	}
	touchedScopes := make(map[string]struct{}, len(query.TouchedStateScopeIDs))
	for _, sc := range query.TouchedStateScopeIDs {
		if trimmed := strings.TrimSpace(sc); trimmed != "" {
			touchedScopes[trimmed] = struct{}{}
		}
	}

	seenResourceKey := make(map[string]struct{})
	addStateRows := func(rows []rawStateFactRow) {
		for _, row := range rows {
			doc := row.Decoded
			mode := strings.ToLower(strings.TrimSpace(doc.Mode))
			resType := strings.TrimSpace(doc.Type)
			addr := strings.TrimSpace(doc.Address)
			if addr == "" || resType == "terraform_remote_state" {
				continue
			}
			key := row.ScopeID + "\x00" + addr
			if _, dup := seenResourceKey[key]; dup {
				continue
			}
			seenResourceKey[key] = struct{}{}

			lineage := strings.TrimSpace(doc.Lineage)
			stateUID := strings.TrimSpace(doc.UID)
			if stateUID == "" && row.ScopeID != "" && lineage != "" {
				stateUID = facts.StableID("TerraformStateCanonicalNode", map[string]any{
					"kind":    "resource",
					"scope":   row.ScopeID,
					"lineage": lineage,
					"key":     addr,
				})
			}
			modAddr := extractModuleAddressFromPayload(addr, doc.Module)
			arn := strings.TrimSpace(doc.Attributes.ARN)
			resID := strings.TrimSpace(doc.Attributes.ID)
			name := strings.TrimSpace(doc.Attributes.Name)
			anchors := extractCorrelationAnchorHashes(doc.CorrelationAnchors)

			if row.ScopeID != "" {
				touchedScopes[row.ScopeID] = struct{}{}
			}
			switch mode {
			case "data":
				evidence.DataCloudMatches = append(evidence.DataCloudMatches, tfstatecloud.DataCloudStateMatch{
					StateScopeID:     row.ScopeID,
					Lineage:          lineage,
					Address:          addr,
					ModuleAddress:    modAddr,
					DataSourceType:   resType,
					StateResourceUID: stateUID,
					ARN:              arn,
					ResourceID:       resID,
					Name:             name,
					AnchorHashes:     anchors,
				})
			case "managed":
				if modAddr != "" {
					evidence.ManagedAnchorMatches = append(evidence.ManagedAnchorMatches, tfstatecloud.ManagedAnchorStateMatch{
						StateScopeID:     row.ScopeID,
						Lineage:          lineage,
						Address:          addr,
						ModuleAddress:    modAddr,
						ResourceType:     resType,
						StateResourceUID: stateUID,
						ARN:              arn,
						ResourceID:       resID,
						Name:             name,
						AnchorHashes:     anchors,
					})
				}
			}
		}
	}

	if len(query.CloudARNs) > 0 {
		arnRows, err := s.queryStateRows(
			db.WithQuerySummary(ctx, "tfstate_cross_stack_arn_probe"),
			crossStackARNProbeSQL,
			array.StringArray(query.CloudARNs),
			limit,
		)
		if err != nil {
			return tfstatecloud.CrossStackEvidence{}, fmt.Errorf("load cross-stack ARN matches: %w", err)
		}
		addStateRows(arnRows)
	}

	if len(query.CloudResourceIDs) > 0 || len(query.PhysicalAnchorHashes) > 0 {
		anchorRows, err := s.queryStateRows(
			db.WithQuerySummary(ctx, "tfstate_cross_stack_anchor_probe"),
			crossStackIDAndAnchorSQL,
			array.StringArray(query.CloudResourceIDs),
			array.StringArray(query.PhysicalAnchorHashes),
			limit,
		)
		if err != nil {
			return tfstatecloud.CrossStackEvidence{}, fmt.Errorf("load cross-stack ID/anchor matches: %w", err)
		}
		addStateRows(anchorRows)
	}

	if query.TagSearchEnabled && len(query.CandidateResourceTypes) > 0 {
		tagCandidates, err := s.loadTagStateCandidates(ctx, query.CandidateResourceTypes, limit)
		if err != nil {
			return tfstatecloud.CrossStackEvidence{}, err
		}
		evidence.TagStateCandidates = tagCandidates
		for _, tc := range tagCandidates {
			if tc.StateScopeID != "" {
				touchedScopes[tc.StateScopeID] = struct{}{}
			}
		}
	}

	scopeList := sortedMapKeys(touchedScopes)
	if len(scopeList) > 0 {
		remoteRows, err := s.queryStateRows(
			db.WithQuerySummary(ctx, "tfstate_cross_stack_remote_state"),
			crossStackRemoteStateSQL,
			array.StringArray(scopeList),
		)
		if err != nil {
			return tfstatecloud.CrossStackEvidence{}, fmt.Errorf("load cross-stack terraform_remote_state rows: %w", err)
		}
		evidence.RemoteStateReads = parseRemoteStateReads(remoteRows)
	}

	if err := s.resolveBackendsAndModules(ctx, scopeList, &evidence); err != nil {
		return tfstatecloud.CrossStackEvidence{}, err
	}
	return evidence, nil
}
