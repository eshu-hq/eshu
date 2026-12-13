// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"errors"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/codemodel"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// AmbiguousResponse wraps codemodel.AmbiguousRelationshipsResponse with
// canonical PaginationMetadata so codemodel does not import query/pagination.
func AmbiguousResponse(
	req codemodel.RelationshipsRequest,
	resolution codemodel.RelationshipStoryResolution,
) map[string]any {
	resp := codemodel.AmbiguousRelationshipsResponse(req, resolution)
	offset := req.Offset
	if offset < 0 {
		offset = 0
	}
	resp["pagination"] = pagination.OffsetLowerBound(0, req.NormalizedLimit(), offset, false, "")
	return resp
}

// FilterResponse shapes the handler payload after the graph rows
// resolve: it filters both directions by relationship type, then drops
// the direction the caller did not ask for.
//
// It also owns the advertised outgoing_truncated/incoming_truncated
// flags (#7151). "Truncated" means more neighbours exist than were
// returned. The flags always leave here as booleans: a source that never
// clips (the Neo4j collect and the transitive walk have no row ceiling)
// reports false, and a direction the caller did not ask for reports
// false because it was never read, so a dropped side cannot claim a clip.
func FilterResponse(
	response map[string]any,
	direction string,
	relationshipType string,
) map[string]any {
	filtered := make(map[string]any, len(response))
	for key, value := range response {
		filtered[key] = value
	}

	outgoing := FilterRelationships(MapRelationships(response["outgoing"]), relationshipType)
	incoming := FilterRelationships(MapRelationships(response["incoming"]), relationshipType)
	if direction == "incoming" {
		outgoing = []map[string]any{}
	}
	if direction == "outgoing" {
		incoming = []map[string]any{}
	}

	filtered["outgoing"] = outgoing
	filtered["incoming"] = incoming
	filtered["outgoing_truncated"] = direction != "incoming" && querycontract.BoolVal(response, "outgoing_truncated")
	filtered["incoming_truncated"] = direction != "outgoing" && querycontract.BoolVal(response, "incoming_truncated")
	return filtered
}

// PaginateResponse deterministically sorts and bounds outgoing and incoming
// relationship slices and attaches canonical pagination metadata (#12742).
// When applyOffset is true (content fallback and NornicDB paths where the
// backend did not execute SKIP $offset), offset slicing runs in Go before
// truncation detection.
func PaginateResponse(
	response map[string]any,
	direction string,
	limit int,
	offset int,
	applyOffset bool,
) map[string]any {
	if limit <= 0 {
		limit = codemodel.RelationshipsDefaultLimit
	}
	if limit > codemodel.RelationshipsMaxLimit {
		limit = codemodel.RelationshipsMaxLimit
	}
	if offset < 0 {
		offset = 0
	}
	outgoing := MapRelationships(response["outgoing"])
	incoming := MapRelationships(response["incoming"])
	if outgoing == nil {
		outgoing = []map[string]any{}
	}
	if incoming == nil {
		incoming = []map[string]any{}
	}
	sortRelationshipRows(outgoing, "target")
	sortRelationshipRows(incoming, "source")

	if applyOffset {
		outgoing = sliceRelationshipOffset(outgoing, offset)
		incoming = sliceRelationshipOffset(incoming, offset)
	}
	outTrunc := direction != "incoming" && (len(outgoing) > limit || querycontract.BoolVal(response, "outgoing_truncated"))
	if len(outgoing) > limit {
		outgoing = outgoing[:limit]
	}
	inTrunc := direction != "outgoing" && (len(incoming) > limit || querycontract.BoolVal(response, "incoming_truncated"))
	if len(incoming) > limit {
		incoming = incoming[:limit]
	}
	truncated := outTrunc || inTrunc
	returned := len(outgoing)
	if len(incoming) > returned {
		returned = len(incoming)
	}
	page := pagination.OffsetLowerBound(returned, limit, offset, truncated, "")
	var nextOffset any
	if truncated && returned > 0 && offset+returned <= codemodel.RelationshipsMaxOffset {
		nextOffset = offset + returned
	} else if offset+returned > codemodel.RelationshipsMaxOffset {
		page.NextArgs = nil
	}
	response["outgoing"] = outgoing
	response["incoming"] = incoming
	response["limit"] = limit
	response["offset"] = offset
	response["truncated"] = truncated
	response["outgoing_truncated"] = outTrunc
	response["incoming_truncated"] = inTrunc
	response["next_offset"] = nextOffset
	response["pagination"] = page
	return response
}

func sliceRelationshipOffset(rows []map[string]any, offset int) []map[string]any {
	if offset <= 0 {
		return rows
	}
	if offset >= len(rows) {
		return []map[string]any{}
	}
	return rows[offset:]
}

func sortRelationshipRows(rows []map[string]any, prefix string) {
	idKey := prefix + "_id"
	nameKey := prefix + "_name"
	sort.SliceStable(rows, func(i, j int) bool {
		if di, dj := querycontract.IntVal(rows[i], "depth"), querycontract.IntVal(rows[j], "depth"); di != dj {
			return di < dj
		}
		if ti, tj := querycontract.StringVal(rows[i], "type"), querycontract.StringVal(rows[j], "type"); ti != tj {
			return ti < tj
		}
		if idi, idj := querycontract.StringVal(rows[i], idKey), querycontract.StringVal(rows[j], idKey); idi != idj {
			return idi < idj
		}
		if ni, nj := querycontract.StringVal(rows[i], nameKey), querycontract.StringVal(rows[j], nameKey); ni != nj {
			return ni < nj
		}
		if ci, cj := querycontract.StringVal(rows[i], "call_kind"), querycontract.StringVal(rows[j], "call_kind"); ci != cj {
			return ci < cj
		}
		if ri, rj := querycontract.StringVal(rows[i], "reason"), querycontract.StringVal(rows[j], "reason"); ri != rj {
			return ri < rj
		}
		return querycontract.FloatVal(rows[i], "confidence") < querycontract.FloatVal(rows[j], "confidence")
	})
}

// FilterRelationships drops relationships whose type does not match,
// case-insensitively. An empty type keeps every relationship.
func FilterRelationships(relationships []map[string]any, relationshipType string) []map[string]any {
	if len(relationships) == 0 {
		return []map[string]any{}
	}
	if relationshipType == "" {
		return relationships
	}

	filtered := make([]map[string]any, 0, len(relationships))
	for _, relationship := range relationships {
		if strings.EqualFold(querycontract.StringVal(relationship, "type"), relationshipType) {
			filtered = append(filtered, relationship)
		}
	}
	return filtered
}

// MapRelationships coerces a response leg to relationship rows,
// dropping nulls the way the pre-split shape did.
func MapRelationships(value any) []map[string]any {
	relationships, ok := value.([]map[string]any)
	if ok {
		return relationships
	}
	return querycontract.FilterNullRelationships(value)
}

// Capability resolves the contract capability for one direction and
// relationship type.
func Capability(direction, relationshipType string) string {
	switch relationshipType {
	case "CALLS":
		if direction == "incoming" {
			return "call_graph.direct_callers"
		}
		return "call_graph.direct_callees"
	case "IMPORTS":
		return "symbol_graph.imports"
	case "INHERITS", "OVERRIDES":
		return "symbol_graph.inheritance"
	default:
		return "call_graph.direct_callees"
	}
}

// TransitiveCapability resolves the contract capability for transitive
// CALLS in one direction.
func TransitiveCapability(direction string) string {
	if direction == "incoming" {
		return "call_graph.transitive_callers"
	}
	return "call_graph.transitive_callees"
}

// TransitiveUnsupportedMessage renders the capability-gate message for
// transitive CALLS in one direction.
func TransitiveUnsupportedMessage(direction string) string {
	if direction == "incoming" {
		return "transitive callers require authoritative graph mode"
	}
	return "transitive callees require authoritative graph mode"
}

// NormalizeDirection coerces the direction filter the relationships
// handler accepts.
func NormalizeDirection(direction string) (string, error) {
	switch normalized := strings.ToLower(strings.TrimSpace(direction)); normalized {
	case "", "incoming", "outgoing":
		return normalized, nil
	default:
		return "", errors.New("direction must be incoming or outgoing")
	}
}
