// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	cloudResourceRelationshipsFailedMessage = "cloud resource relationships query failed"
	cloudResourceRelCursorVersion           = 1
	cloudResourceRelCursorMaxLength         = 4096
	cloudResourceRelIDMaxBytes              = 512
	cloudResourceRelFilterMaxBytes          = 256
)

var (
	errCloudResourceRelInvalidCursor = errors.New("cursor is invalid or does not match query filters; restart paging without it")
	errCloudResourceRelAmbiguous     = errors.New("ambiguous cloud resource identifier; specify canonical uid, arn, or account_id")
)

// CloudResourceRelationshipNode describes one endpoint (anchor or neighbor) of
// a 1-hop cloud resource relationship.
type CloudResourceRelationshipNode struct {
	UID          string         `json:"uid,omitempty"`
	Name         string         `json:"name,omitempty"`
	ResourceType string         `json:"resource_type,omitempty"`
	AccountID    string         `json:"account_id,omitempty"`
	Region       string         `json:"region,omitempty"`
	ARN          string         `json:"arn,omitempty"`
	Label        string         `json:"label,omitempty"`
	Attributes   map[string]any `json:"attributes,omitempty"`
}

// CloudResourceRelationshipEdge is one bounded 1-hop relationship adjacent to
// the requested CloudResource anchor.
type CloudResourceRelationshipEdge struct {
	Direction        string                        `json:"direction"`
	RelationshipType string                        `json:"relationship_type"`
	Source           CloudResourceRelationshipNode `json:"source"`
	Target           CloudResourceRelationshipNode `json:"target"`
	Attributes       map[string]any                `json:"attributes,omitempty"`
}

type cloudResourceRelCursor struct {
	Version          int    `json:"v"`
	AnchorUID        string `json:"anchor_uid"`
	Direction        string `json:"dir"`
	RelationshipType string `json:"rel_type"`
	PeerKey          string `json:"peer_key"`
	EdgeID           string `json:"edge_id"`
	FilterDirection  string `json:"f_dir"`
	FilterRelType    string `json:"f_rel,omitempty"`
	FilterTargetType string `json:"f_tgt,omitempty"`
	FilterAccountID  string `json:"f_acct,omitempty"`
}

// mountCloudResourceRelationshipRoutes registers the 1-hop cloud resource
// relationship traversal endpoint on InfraHandler.
func (h *InfraHandler) mountCloudResourceRelationshipRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v0/cloud/resources/{id}/relationships", h.listCloudResourceRelationships)
}

// listCloudResourceRelationships serves bounded, keyset-paginated 1-hop inbound
// and outbound relationships for one CloudResource anchored by uid, arn, or
// resource_id.
//
// GET /api/v0/cloud/resources/{id}/relationships?direction=&relationship_type=&target_type=&account_id=&limit=&cursor=
func (h *InfraHandler) listCloudResourceRelationships(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryCloudResourceList,
		"GET /api/v0/cloud/resources/{id}/relationships",
		cloudResourceListCapability,
	)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), cloudResourceListCapability) {
		WriteContractError(
			w, r, http.StatusNotImplemented,
			"cloud resource relationships require the authoritative graph",
			ErrorCodeUnsupportedCapability, cloudResourceListCapability,
			h.profile(), querycontract.RequiredProfile(cloudResourceListCapability),
		)
		return
	}
	if h == nil || h.Neo4j == nil {
		WriteContractError(
			w, r, http.StatusServiceUnavailable,
			"cloud resource relationships require the authoritative graph",
			ErrorCodeBackendUnavailable, cloudResourceListCapability,
			h.profile(), querycontract.RequiredProfile(cloudResourceListCapability),
		)
		return
	}

	filter, cursor, ok := parseCloudResourceRelRequest(w, r)
	if !ok {
		return
	}

	start := time.Now()
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		recordCloudResourceList(r.Context(), start, 0, 0, false, "ok")
		writeCloudResourceNotFound(w, r, h.profile())
		return
	}

	anchor, found, err := h.findCloudResourceRelationshipAnchor(r.Context(), filter.ID, filter.AccountID, access)
	if err != nil {
		if errors.Is(err, errCloudResourceRelAmbiguous) {
			WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		recordCloudResourceList(r.Context(), start, 0, 0, false, "graph_error")
		writeReadFailure(w, r, err, cloudResourceListCapability, cloudResourceRelationshipsFailedMessage)
		return
	}
	if !found {
		recordCloudResourceList(r.Context(), start, 0, 0, false, "ok")
		writeCloudResourceNotFound(w, r, h.profile())
		return
	}
	if cursor != nil && cursor.AnchorUID != anchor.UID {
		WriteError(w, http.StatusBadRequest, errCloudResourceRelInvalidCursor.Error())
		return
	}

	cypher, params := buildCloudResourceRelationshipsQuery(anchor.UID, filter, cursor, access)
	rows, err := h.Neo4j.Run(r.Context(), cypher, params)
	if err != nil {
		recordCloudResourceList(r.Context(), start, 0, 0, false, "graph_error")
		writeReadFailure(w, r, err, cloudResourceListCapability, cloudResourceRelationshipsFailedMessage)
		return
	}

	scanned := len(rows)
	truncated := len(rows) > filter.Limit
	if truncated {
		rows = rows[:filter.Limit]
	}

	ruleEndpoints, err := h.hydrateCloudResourceRuleEndpoints(r.Context(), rows, access)
	if err != nil {
		recordCloudResourceList(r.Context(), start, scanned, 0, truncated, "graph_error")
		writeReadFailure(w, r, err, cloudResourceListCapability, cloudResourceRelationshipsFailedMessage)
		return
	}

	edges := make([]CloudResourceRelationshipEdge, 0, len(rows))
	for _, row := range rows {
		edges = append(edges, decodeCloudResourceRelEdge(anchor, row, ruleEndpoints))
	}

	var nextCursor string
	if truncated && len(rows) > 0 {
		last := rows[len(rows)-1]
		token, encErr := encodeCloudResourceRelCursor(cloudResourceRelCursor{
			Version:          cloudResourceRelCursorVersion,
			AnchorUID:        anchor.UID,
			Direction:        StringVal(last, "direction"),
			RelationshipType: StringVal(last, "relationship_type"),
			PeerKey:          StringVal(last, "peer_key"),
			EdgeID:           StringVal(last, "edge_id"),
			FilterDirection:  filter.Direction,
			FilterRelType:    strings.ToUpper(filter.RelationshipType),
			FilterTargetType: strings.ToLower(filter.TargetType),
			FilterAccountID:  filter.AccountID,
		})
		if encErr != nil {
			recordCloudResourceList(r.Context(), start, scanned, 0, truncated, "graph_error")
			writeReadFailure(w, r, encErr, cloudResourceListCapability, cloudResourceRelationshipsFailedMessage)
			return
		}
		nextCursor = token
	}

	recordCloudResourceList(r.Context(), start, scanned, len(edges), truncated, "ok")
	writeCloudResourceRelResponse(w, r, h.profile(), anchor, filter, edges, cursor != nil, truncated, nextCursor)
}

func writeCloudResourceNotFound(w http.ResponseWriter, r *http.Request, profile QueryProfile) {
	WriteContractError(
		w, r, http.StatusNotFound,
		"cloud resource not found",
		ErrorCodeNotFound, cloudResourceListCapability,
		profile, querycontract.RequiredProfile(cloudResourceListCapability),
	)
}

func parseCloudResourceRelRequest(w http.ResponseWriter, r *http.Request) (cloudResourceRelFilter, *cloudResourceRelCursor, bool) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" || len(id) > cloudResourceRelIDMaxBytes {
		WriteError(w, http.StatusBadRequest, "resource id is required and must be at most 512 bytes")
		return cloudResourceRelFilter{}, nil, false
	}

	direction := strings.ToLower(strings.TrimSpace(QueryParam(r, "direction")))
	if direction == "" {
		direction = cloudResourceRelDirectionBoth
	}
	switch direction {
	case cloudResourceRelDirectionBoth, cloudResourceRelDirectionInbound, cloudResourceRelDirectionOutbound:
	default:
		WriteError(w, http.StatusBadRequest, "direction must be one of inbound, outbound, or both")
		return cloudResourceRelFilter{}, nil, false
	}

	relType := strings.TrimSpace(QueryParam(r, "relationship_type"))
	if len(relType) > cloudResourceRelFilterMaxBytes {
		WriteError(w, http.StatusBadRequest, "relationship_type must be at most 256 bytes")
		return cloudResourceRelFilter{}, nil, false
	}
	targetType := strings.TrimSpace(QueryParam(r, "target_type"))
	if len(targetType) > cloudResourceRelFilterMaxBytes {
		WriteError(w, http.StatusBadRequest, "target_type must be at most 256 bytes")
		return cloudResourceRelFilter{}, nil, false
	}
	accountID := strings.TrimSpace(QueryParam(r, "account_id"))
	if len(accountID) > cloudResourceRelFilterMaxBytes {
		WriteError(w, http.StatusBadRequest, "account_id must be at most 256 bytes")
		return cloudResourceRelFilter{}, nil, false
	}

	limit, ok := parseCloudResourceListLimit(w, r)
	if !ok {
		return cloudResourceRelFilter{}, nil, false
	}

	filter := cloudResourceRelFilter{
		ID:               id,
		Direction:        direction,
		RelationshipType: relType,
		TargetType:       targetType,
		AccountID:        accountID,
		Limit:            limit,
	}

	rawCursor := QueryParam(r, "cursor")
	if rawCursor == "" {
		return filter, nil, true
	}
	decoded, err := decodeCloudResourceRelCursor(rawCursor, filter)
	if err != nil {
		WriteError(w, http.StatusBadRequest, err.Error())
		return cloudResourceRelFilter{}, nil, false
	}
	return filter, &decoded, true
}

func (h *InfraHandler) findCloudResourceRelationshipAnchor(
	ctx context.Context,
	id string,
	accountID string,
	access querycontract.RepositoryAccessFilter,
) (CloudResourceRelationshipNode, bool, error) {
	for _, prop := range cloudResourceAnchorLookupProps {
		cypher, params := buildCloudResourceRelAnchorQuery(prop, id, accountID, access)
		rows, err := h.Neo4j.Run(ctx, cypher, params)
		if err != nil {
			return CloudResourceRelationshipNode{}, false, err
		}
		if len(rows) == 0 {
			continue
		}
		if len(rows) > 1 {
			return CloudResourceRelationshipNode{}, false, errCloudResourceRelAmbiguous
		}
		row := rows[0]
		uid := StringVal(row, "uid")
		if uid == "" {
			uid = StringVal(row, "id")
		}
		return CloudResourceRelationshipNode{
			UID:          uid,
			Name:         StringVal(row, "name"),
			ResourceType: StringVal(row, "resource_type"),
			AccountID:    StringVal(row, "account_id"),
			Region:       StringVal(row, "region"),
			ARN:          StringVal(row, "arn"),
			Label:        "CloudResource",
		}, true, nil
	}
	return CloudResourceRelationshipNode{}, false, nil
}

func (h *InfraHandler) hydrateCloudResourceRuleEndpoints(
	ctx context.Context,
	rows []map[string]any,
	access querycontract.RepositoryAccessFilter,
) (map[string][]map[string]any, error) {
	seen := make(map[string]struct{})
	ruleUIDs := make([]string, 0)
	for _, row := range rows {
		labels := stringSliceVal(row, "peer_labels")
		if !hasGraphLabel(labels, "SecurityGroupRule") {
			continue
		}
		uid := StringVal(row, "peer_uid")
		if uid == "" {
			continue
		}
		if _, dup := seen[uid]; dup {
			continue
		}
		seen[uid] = struct{}{}
		ruleUIDs = append(ruleUIDs, uid)
	}
	if len(ruleUIDs) == 0 {
		return nil, nil
	}

	cypher, params := buildCloudResourceRuleEndpointsQuery(ruleUIDs, access)
	endRows, err := h.Neo4j.Run(ctx, cypher, params)
	if err != nil {
		return nil, err
	}
	byRule := make(map[string][]map[string]any, len(ruleUIDs))
	for _, endRow := range endRows {
		ruleUID := StringVal(endRow, "rule_uid")
		if ruleUID == "" {
			continue
		}
		byRule[ruleUID] = append(byRule[ruleUID], redactRuleEndpointRow(endRow))
	}
	return byRule, nil
}

func encodeCloudResourceRelCursor(cursor cloudResourceRelCursor) (string, error) {
	raw, err := json.Marshal(cursor)
	if err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	if len(token) > cloudResourceRelCursorMaxLength {
		return "", fmt.Errorf("encoded cursor length %d exceeds bound %d", len(token), cloudResourceRelCursorMaxLength)
	}
	return token, nil
}

func decodeCloudResourceRelCursor(token string, filter cloudResourceRelFilter) (cloudResourceRelCursor, error) {
	if token == "" || strings.TrimSpace(token) != token || len(token) > cloudResourceRelCursorMaxLength {
		return cloudResourceRelCursor{}, errCloudResourceRelInvalidCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return cloudResourceRelCursor{}, errCloudResourceRelInvalidCursor
	}
	var cursor cloudResourceRelCursor
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cursor); err != nil {
		return cloudResourceRelCursor{}, errCloudResourceRelInvalidCursor
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return cloudResourceRelCursor{}, errCloudResourceRelInvalidCursor
	}
	if cursor.Version != cloudResourceRelCursorVersion ||
		cursor.AnchorUID == "" ||
		(cursor.Direction != cloudResourceRelDirectionInbound && cursor.Direction != cloudResourceRelDirectionOutbound) ||
		cursor.RelationshipType == "" ||
		cursor.EdgeID == "" ||
		cursor.FilterDirection != filter.Direction ||
		cursor.FilterRelType != strings.ToUpper(filter.RelationshipType) ||
		cursor.FilterTargetType != strings.ToLower(filter.TargetType) ||
		cursor.FilterAccountID != filter.AccountID {
		return cloudResourceRelCursor{}, errCloudResourceRelInvalidCursor
	}
	return cursor, nil
}

func writeCloudResourceRelResponse(
	w http.ResponseWriter,
	r *http.Request,
	profile QueryProfile,
	anchor CloudResourceRelationshipNode,
	filter cloudResourceRelFilter,
	edges []CloudResourceRelationshipEdge,
	hasCursor bool,
	truncated bool,
	nextCursor string,
) {
	if edges == nil {
		edges = []CloudResourceRelationshipEdge{}
	}
	scope := map[string]string{
		"id":        filter.ID,
		"direction": filter.Direction,
	}
	if filter.RelationshipType != "" {
		scope["relationship_type"] = filter.RelationshipType
	}
	if filter.TargetType != "" {
		scope["target_type"] = filter.TargetType
	}
	if filter.AccountID != "" {
		scope["account_id"] = filter.AccountID
	}

	var nextArgs map[string]any
	body := map[string]any{
		"resource":      anchor,
		"relationships": edges,
		"count":         len(edges),
		"limit":         filter.Limit,
		"truncated":     truncated,
		"has_more":      truncated,
		"scope":         scope,
	}
	if truncated && nextCursor != "" {
		body["next_cursor"] = nextCursor
		nextArgs = map[string]any{"cursor": nextCursor}
	}
	body["pagination"] = pagination.CursorLowerBoundScan(len(edges), filter.Limit, hasCursor, truncated, truncated, nextArgs, "")

	WriteSuccess(w, r, http.StatusOK, body, BuildTruthEnvelope(
		profile,
		cloudResourceListCapability,
		TruthBasisAuthoritativeGraph,
		"resolved 1-hop cloud resource relationships from the authoritative graph",
	))
}
