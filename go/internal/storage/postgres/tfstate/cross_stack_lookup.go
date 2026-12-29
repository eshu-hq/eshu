// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	tfstatecloud "github.com/eshu-hq/eshu/go/internal/contract/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	tfstatebackend "github.com/eshu-hq/eshu/go/internal/tfstate/resolver"
)

// CrossStackStore queries Postgres active Terraform state generations and config
// commits to supply Phase 2 cross-stack and tag-correlation evidence.
type CrossStackStore struct {
	DB              db.Queryer
	DriftLoader     PostgresDriftEvidenceLoader
	BackendResolver *tfstatebackend.Resolver
	Instruments     *telemetry.Instruments
	Logger          *slog.Logger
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
		arnRows, arnTruncated, err := s.queryPaginatedStateRowsWithTruncated(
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
		if arnTruncated {
			evidence.Truncated = true
		}
		appendCrossStackStateRows(arnRows, seenResourceKey, touchedScopes, &evidence)
	}

	if len(query.CloudResourceIDs) > 0 || len(query.PhysicalAnchorHashes) > 0 {
		anchorRows, anchorTruncated, err := s.queryPaginatedStateRowsWithTruncated(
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
		if anchorTruncated {
			evidence.Truncated = true
		}
		appendCrossStackStateRows(anchorRows, seenResourceKey, touchedScopes, &evidence)
	}

	if query.TagSearchEnabled && len(query.CandidateResourceTypes) > 0 {
		tagCandidates, tagTruncated, err := s.loadTagStateCandidates(ctx, query.CandidateResourceTypes, limit, maxRows)
		if err != nil {
			return tfstatecloud.CrossStackEvidence{}, err
		}
		if tagTruncated {
			evidence.Truncated = true
		}
		evidence.TagStateCandidates = tagCandidates
		for _, tc := range tagCandidates {
			if tc.StateScopeID != "" {
				touchedScopes[tc.StateScopeID] = struct{}{}
			}
		}
	}

	scopeList := sortedMapKeys(touchedScopes)
	remoteRows, remoteTruncated, err := s.queryPaginatedStateRowsWithTruncated(
		ctx,
		"tfstate_cross_stack_remote_state",
		crossStackRemoteStateSQL,
		limit,
		maxRows,
		func(pageLimit int, cursorScope, cursorFact string) []any {
			return []any{array.StringArray(nil), pageLimit, cursorScope, cursorFact}
		},
	)
	if err != nil {
		return tfstatecloud.CrossStackEvidence{}, fmt.Errorf("load cross-stack terraform_remote_state rows: %w", err)
	}
	if remoteTruncated {
		evidence.Truncated = true
	}
	var unredactedCoords map[int]unredactedRemoteStateCoords
	evidence.RemoteStateReads, unredactedCoords = parseRemoteStateReadsWithCoords(remoteRows)

	if err := s.resolveBackendsAndModules(ctx, scopeList, unredactedCoords, &evidence); err != nil {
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

func (s CrossStackStore) logger() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.Default()
}

func (s CrossStackStore) recordTagCorrelationTruncated(ctx context.Context) {
	if s.Instruments == nil || s.Instruments.TerraformStateTagCorrelations == nil {
		return
	}
	s.Instruments.TerraformStateTagCorrelations.Add(
		ctx,
		1,
		metric.WithAttributes(telemetry.AttrOutcome("truncated")),
	)
}

func queryKeysetPages[T any](
	ctx context.Context,
	logger *slog.Logger,
	querySummary string,
	limit int,
	maxRows int,
	fetchPage func(queryCtx context.Context, pageLimit int, cursorScope, cursorFact string) ([]T, error),
	cursorFor func(row T) (string, string),
) ([]T, bool, error) {
	if limit <= 0 {
		limit = defaultCrossStackLookupLimit
	}
	if maxRows <= 0 {
		maxRows = defaultCrossStackMaxRows
	}
	if logger == nil {
		logger = slog.Default()
	}

	var (
		all         []T
		cursorScope string
		cursorFact  string
	)
	for {
		remaining := maxRows - len(all)
		if remaining <= 0 {
			break
		}
		// Request remaining+1 on the final boundary page so an exact-maxRows
		// result reports truncated=false and truncation only fires when at
		// least one extra row beyond maxRows actually exists.
		isFinalBoundary := limit >= remaining
		requestLimit := limit
		if isFinalBoundary {
			requestLimit = remaining + 1
		}
		page, err := fetchPage(db.WithQuerySummary(ctx, querySummary), requestLimit, cursorScope, cursorFact)
		if err != nil {
			return nil, false, err
		}
		if isFinalBoundary {
			if len(page) > remaining {
				page = page[:remaining]
				all = append(all, page...)
				lastScope, lastFact := cursorFor(all[len(all)-1])
				logger.WarnContext(ctx, "tfstate cross-stack lookup reached max_rows safety ceiling",
					slog.String("query_summary", querySummary),
					slog.Int("max_rows", maxRows),
					slog.String("last_scope_id", lastScope),
					slog.String("last_fact_id", lastFact),
				)
				if span := trace.SpanFromContext(ctx); span.IsRecording() {
					span.SetAttributes(attribute.Bool("tfstate_cross_stack_truncated", true))
				}
				return all, true, nil
			}
			all = append(all, page...)
			return all, false, nil
		}
		all = append(all, page...)
		if len(page) < requestLimit {
			return all, false, nil
		}
		nextScope, nextFact := cursorFor(page[len(page)-1])
		if nextScope == cursorScope && nextFact == cursorFact {
			return all, false, nil
		}
		cursorScope = nextScope
		cursorFact = nextFact
	}
	return all, false, nil
}

func (s CrossStackStore) queryPaginatedStateRowsWithTruncated(
	ctx context.Context,
	querySummary string,
	sqlText string,
	limit int,
	maxRows int,
	buildArgs func(pageLimit int, cursorScope, cursorFact string) []any,
) ([]rawStateFactRow, bool, error) {
	return queryKeysetPages(
		ctx,
		s.logger(),
		querySummary,
		limit,
		maxRows,
		func(queryCtx context.Context, pageLimit int, cursorScope, cursorFact string) ([]rawStateFactRow, error) {
			return s.queryStateRows(queryCtx, sqlText, buildArgs(pageLimit, cursorScope, cursorFact)...)
		},
		func(row rawStateFactRow) (string, string) {
			return row.ScopeID, row.FactID
		},
	)
}
