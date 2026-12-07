// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"fmt"
	"strings"

	tfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// CrossStackStore queries Postgres active Terraform state generations and config
// commits to supply Phase 2 cross-stack and tag-correlation evidence.
type CrossStackStore struct {
	DB              db.Queryer
	DriftLoader     PostgresDriftEvidenceLoader
	BackendResolver *tfstatebackend.Resolver
	Limit           int
	MaxRows         int
}

// NewCrossStackStore constructs a bounded CrossStackStore backed by database.
func NewCrossStackStore(database db.Queryer) CrossStackStore {
	return CrossStackStore{
		DB:              database,
		DriftLoader:     PostgresDriftEvidenceLoader{DB: database},
		BackendResolver: tfstatebackend.NewResolver(PostgresTerraformBackendQuery{DB: database}),
		Limit:           defaultCrossStackLookupLimit,
		MaxRows:         defaultCrossStackMaxRows,
	}
}

type stateCorrelationAnchorJSON struct {
	AnchorKind string `json:"anchor_kind"`
	ValueHash  string `json:"value_hash"`
}

type stateAttributesJSON struct {
	ARN     any            `json:"arn"`
	ID      any            `json:"id"`
	Name    any            `json:"name"`
	Backend any            `json:"backend"`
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
	Attributes         stateAttributesJSON          `json:"attributes"`
	CorrelationAnchors []stateCorrelationAnchorJSON `json:"correlation_anchors"`
}

type tagObservationPayloadJSON struct {
	ResourceAddress string `json:"resource_address"`
	TagKey          any    `json:"tag_key"`
	TagValue        any    `json:"tag_value"`
}

type rawStateFactRow struct {
	FactID       string
	ScopeID      string
	GenerationID string
	Lineage      string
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
	maxRows := s.MaxRows
	if maxRows <= 0 {
		maxRows = defaultCrossStackMaxRows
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

	if len(query.CloudARNs) > 0 {
		arnRows, err := s.queryPaginatedStateRows(
			ctx,
			"tfstate_cross_stack_arn_probe",
			crossStackARNProbeSQL,
			limit,
			maxRows,
			func(pageLimit int, cursorScope, cursorFact string) []any {
				return []any{array.StringArray(query.CloudARNs), pageLimit, cursorScope, cursorFact}
			},
		)
		if err != nil {
			return tfstatecloud.CrossStackEvidence{}, fmt.Errorf("load cross-stack ARN matches: %w", err)
		}
		appendCrossStackStateRows(arnRows, seenResourceKey, touchedScopes, &evidence)
	}

	if len(query.CloudResourceIDs) > 0 || len(query.PhysicalAnchorHashes) > 0 {
		anchorRows, err := s.queryPaginatedStateRows(
			ctx,
			"tfstate_cross_stack_anchor_probe",
			crossStackIDAndAnchorSQL,
			limit,
			maxRows,
			func(pageLimit int, cursorScope, cursorFact string) []any {
				return []any{
					array.StringArray(query.CloudResourceIDs),
					array.StringArray(query.PhysicalAnchorHashes),
					pageLimit,
					cursorScope,
					cursorFact,
				}
			},
		)
		if err != nil {
			return tfstatecloud.CrossStackEvidence{}, fmt.Errorf("load cross-stack ID/anchor matches: %w", err)
		}
		appendCrossStackStateRows(anchorRows, seenResourceKey, touchedScopes, &evidence)
	}

	if query.TagSearchEnabled && len(query.CandidateResourceTypes) > 0 {
		tagCandidates, err := s.loadTagStateCandidates(ctx, query.CandidateResourceTypes, limit, maxRows)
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
		remoteRows, err := s.queryPaginatedStateRows(
			ctx,
			"tfstate_cross_stack_remote_state",
			crossStackRemoteStateSQL,
			limit,
			maxRows,
			func(pageLimit int, cursorScope, cursorFact string) []any {
				return []any{array.StringArray(scopeList), pageLimit, cursorScope, cursorFact}
			},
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

func appendCrossStackStateRows(
	rows []rawStateFactRow,
	seenResourceKey map[string]struct{},
	touchedScopes map[string]struct{},
	evidence *tfstatecloud.CrossStackEvidence,
) {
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

		lineage := strings.TrimSpace(row.Lineage)
		stateUID := deriveStateResourceUID(row.ScopeID, lineage, addr)
		modAddr := extractModuleAddressFromPayload(addr, doc.Module)
		arn := extractUnredactedAttrString(doc.Attributes.ARN)
		resID := extractUnredactedAttrString(doc.Attributes.ID)
		name := extractUnredactedAttrString(doc.Attributes.Name)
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
