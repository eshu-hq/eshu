// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts/docs"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const (
	documentationEvidencePacketMaxArrayItems = 50
	documentationEvidencePacketMaxWalkDepth  = 16
)

// DocumentationEvidencePacketWithFilter reads the latest evidence packet for
// filter.FindingID from fact_records via Postgres, scoped by
// filter.AllowedRepositoryIDs/AllowedScopeIDs, and applies the #2164
// source-ACL disclosure rule: a denied packet comes back with Denied set and
// its body withheld, a partial packet comes back available with protected
// content withheld behind a partial marker, and a stale-but-permitted packet
// keeps its content and existing freshness/truth labels intact. It is the
// scoped read-model path documentationReadModelStore exposes to
// DocumentationHandler.getEvidencePacket; without a satisfying store the
// handler responds 501 ErrorCodeReadModelUnavailable instead of this
// ACL-aware result.
func (cr *ContentReader) DocumentationEvidencePacketWithFilter(
	ctx context.Context,
	filter documentationEvidencePacketFilter,
) (documentationEvidencePacketReadModel, error) {
	if cr == nil || cr.db == nil || strings.TrimSpace(filter.FindingID) == "" {
		return documentationEvidencePacketReadModel{}, nil
	}
	ctx, span := cr.tracer.Start(
		ctx, "postgres.query",
		trace.WithAttributes(
			attribute.String("db.system", "postgresql"),
			attribute.String("db.operation", "get_documentation_evidence_packet"),
			attribute.String("db.sql.table", "fact_records"),
		),
	)
	defer span.End()

	query, args := buildDocumentationEvidencePacketByFindingSQL(filter)
	rows, err := cr.db.QueryContext(ctx, query, args...)
	if err != nil {
		span.RecordError(err)
		return documentationEvidencePacketReadModel{}, fmt.Errorf("query documentation evidence packet: %w", err)
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			span.RecordError(err)
			return documentationEvidencePacketReadModel{}, fmt.Errorf("query documentation evidence packet: %w", err)
		}
		return documentationEvidencePacketReadModel{}, nil
	}
	packet, err := scanJSONPayload(rows)
	if err != nil {
		span.RecordError(err)
		return documentationEvidencePacketReadModel{}, fmt.Errorf("query documentation evidence packet: %w", err)
	}
	// Honest source-ACL disclosure (#2164 USER-APPROVED policy). A denied packet
	// (binary per-caller deny or a bounded "denied" posture) is access-denied with
	// content withheld: the read model reports Denied so the handler returns a
	// permission_denied error and never returns the protected packet body. A
	// partial packet is returned available but with its protected content withheld
	// behind a partial marker. A stale packet (permitted-but-stale) is returned
	// with content intact and surfaced as stale on the distinct ACL axis. The
	// existing freshness/truth labels (#2138) are preserved and never collapsed.
	readable := binaryReadableFromPermissions(packet)
	boundedState := boundedSourceACLState(packet)
	disposition := boundedAccessDisposition(boundedState, readable)
	if disposition == accessDispositionDenied {
		return documentationEvidencePacketReadModel{
			Denied:       true,
			DeniedReason: documentationPermissionReason(packet),
		}, nil
	}
	applySourceACLDisclosure(packet, readable)
	boundDocumentationEvidencePacket(packet)
	return documentationEvidencePacketReadModel{Available: true, Packet: packet}, nil
}

// boundDocumentationEvidencePacket caps oversized nested arrays in a returned
// documentation evidence packet and stamps explicit truncation metadata when
// any array exceeded documentationEvidencePacketMaxArrayItems. It runs after
// source-ACL withholding so withheld protected fields are never inspected or
// named in truncated_fields.
func boundDocumentationEvidencePacket(packet map[string]any) {
	if len(packet) == 0 {
		return
	}
	truncatedSet := map[string]struct{}{}
	boundDocumentationPacketMap(packet, "", 0, truncatedSet)
	if len(truncatedSet) == 0 {
		return
	}
	fields := make([]string, 0, len(truncatedSet))
	for field := range truncatedSet {
		fields = append(fields, field)
	}
	sort.Strings(fields)
	packet["truncated"] = true
	packet["truncated_fields"] = fields
	packet["truncation_limit"] = documentationEvidencePacketMaxArrayItems
}

func boundDocumentationPacketMap(m map[string]any, prefix string, depth int, truncated map[string]struct{}) {
	if depth >= documentationEvidencePacketMaxWalkDepth {
		if len(m) > 0 {
			for k := range m {
				delete(m, k)
			}
			if prefix != "" {
				truncated[prefix] = struct{}{}
			}
		}
		return
	}
	for key, val := range m {
		if key == "truncated_fields" {
			continue
		}
		path := key
		if prefix != "" {
			path = prefix + "." + key
		}
		switch typed := val.(type) {
		case map[string]any:
			boundDocumentationPacketMap(typed, path, depth+1, truncated)
		case []any:
			if len(typed) > documentationEvidencePacketMaxArrayItems {
				typed = typed[:documentationEvidencePacketMaxArrayItems]
				m[key] = typed
				truncated[path] = struct{}{}
			}
			for _, item := range typed {
				if nested, ok := item.(map[string]any); ok {
					boundDocumentationPacketMap(nested, path, depth+1, truncated)
				}
			}
		case []map[string]any:
			if len(typed) > documentationEvidencePacketMaxArrayItems {
				typed = typed[:documentationEvidencePacketMaxArrayItems]
				m[key] = typed
				truncated[path] = struct{}{}
			}
			for _, nested := range typed {
				boundDocumentationPacketMap(nested, path, depth+1, truncated)
			}
		case []string:
			if len(typed) > documentationEvidencePacketMaxArrayItems {
				m[key] = typed[:documentationEvidencePacketMaxArrayItems]
				truncated[path] = struct{}{}
			}
		}
	}
}

// DocumentationEvidencePacketFreshnessWithFilter reads the freshness state
// of filter.PacketID (optionally compared against filter.SavedPacketVersion)
// from fact_records via Postgres, scoped by filter.AllowedRepositoryIDs and
// filter.AllowedScopeIDs, and applies the same #2164 source-ACL disclosure
// rule as DocumentationEvidencePacketWithFilter: a denied packet comes back
// Denied with no freshness detail exposed. It is the scoped read-model path
// documentationReadModelStore exposes to
// DocumentationHandler.getPacketFreshness; without a satisfying store the
// handler responds 501 ErrorCodeReadModelUnavailable instead.
func (cr *ContentReader) DocumentationEvidencePacketFreshnessWithFilter(
	ctx context.Context,
	filter documentationEvidencePacketFreshnessFilter,
) (documentationEvidencePacketFreshnessReadModel, error) {
	if cr == nil || cr.db == nil || strings.TrimSpace(filter.PacketID) == "" {
		return documentationEvidencePacketFreshnessReadModel{}, nil
	}
	ctx, span := cr.tracer.Start(
		ctx, "postgres.query",
		trace.WithAttributes(
			attribute.String("db.system", "postgresql"),
			attribute.String("db.operation", "check_documentation_packet_freshness"),
			attribute.String("db.sql.table", "fact_records"),
		),
	)
	defer span.End()

	query, args := buildDocumentationEvidencePacketByPacketSQL(filter)
	rows, err := cr.db.QueryContext(ctx, query, args...)
	if err != nil {
		span.RecordError(err)
		return documentationEvidencePacketFreshnessReadModel{}, fmt.Errorf("query documentation evidence packet freshness: %w", err)
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			span.RecordError(err)
			return documentationEvidencePacketFreshnessReadModel{}, fmt.Errorf("query documentation evidence packet freshness: %w", err)
		}
		return documentationEvidencePacketFreshnessReadModel{}, nil
	}
	packet, err := scanJSONPayload(rows)
	if err != nil {
		span.RecordError(err)
		return documentationEvidencePacketFreshnessReadModel{}, fmt.Errorf("query documentation evidence packet freshness: %w", err)
	}
	// Freshness reports only bounded version/state metadata (no content), but a
	// denied posture (binary deny or bounded "denied") is still access-denied:
	// disclosing a packet's freshness for a source the caller cannot read would
	// leak its existence/recency. Partial and stale postures are permitted to
	// report freshness; the disclosure axis is reported separately by the packet
	// readback. (#2164 USER-APPROVED policy.)
	readable := binaryReadableFromPermissions(packet)
	if boundedAccessDisposition(boundedSourceACLState(packet), readable) == accessDispositionDenied {
		return documentationEvidencePacketFreshnessReadModel{
			Denied:       true,
			DeniedReason: documentationPermissionReason(packet),
		}, nil
	}
	latestPacketVersion := stringFromMap(packet, "packet_version")
	packetVersion := strings.TrimSpace(filter.SavedPacketVersion)
	if packetVersion == "" {
		packetVersion = latestPacketVersion
	}
	freshnessState := nestedString(packet, "states", "freshness_state")
	if packetVersion != latestPacketVersion {
		freshnessState = string(FreshnessStale)
	}
	return documentationEvidencePacketFreshnessReadModel{
		Available:           true,
		PacketID:            stringFromMap(packet, "packet_id"),
		PacketVersion:       packetVersion,
		FreshnessState:      freshnessState,
		LatestPacketVersion: latestPacketVersion,
	}, nil
}

func buildDocumentationEvidencePacketByFindingSQL(filter documentationEvidencePacketFilter) (string, []any) {
	args := []any{strings.TrimSpace(filter.FindingID)}
	clauses := documentationEvidencePacketBaseClauses()
	clauses = append(clauses, fmt.Sprintf("COALESCE(fact_records.payload->>'finding_id', fact_records.payload->'finding'->>'finding_id') = $%d", len(args)))
	clauses, args = appendDocumentationAuthorizationClause(
		clauses,
		args,
		"fact_records",
		"ingestion_scopes",
		filter.AllowedRepositoryIDs,
		filter.AllowedScopeIDs,
	)
	return documentationEvidencePacketSQL(filter.AllowedRepositoryIDs, filter.AllowedScopeIDs, clauses), args
}

func buildDocumentationEvidencePacketByPacketSQL(filter documentationEvidencePacketFreshnessFilter) (string, []any) {
	args := []any{strings.TrimSpace(filter.PacketID)}
	clauses := documentationEvidencePacketBaseClauses()
	clauses = append(clauses, fmt.Sprintf("fact_records.payload->>'packet_id' = $%d", len(args)))
	clauses, args = appendDocumentationAuthorizationClause(
		clauses,
		args,
		"fact_records",
		"ingestion_scopes",
		filter.AllowedRepositoryIDs,
		filter.AllowedScopeIDs,
	)
	return documentationEvidencePacketSQL(filter.AllowedRepositoryIDs, filter.AllowedScopeIDs, clauses), args
}

func documentationEvidencePacketBaseClauses() []string {
	return []string{
		"fact_records.fact_kind = '" + docs.EvidencePacketFactKind + "'",
		"fact_records.domain_family = 'documentation'",
		"fact_records.is_tombstone = FALSE",
	}
}

func documentationEvidencePacketSQL(
	allowedRepositoryIDs []string,
	allowedScopeIDs []string,
	clauses []string,
) string {
	scopeJoin := ""
	if documentationAuthorizationApplies(allowedRepositoryIDs, allowedScopeIDs) {
		scopeJoin = "\nLEFT JOIN ingestion_scopes ON ingestion_scopes.scope_id = fact_records.scope_id"
	}
	return fmt.Sprintf(`
SELECT fact_records.payload
FROM fact_records%s
WHERE %s
ORDER BY fact_records.observed_at DESC, fact_records.fact_id DESC
LIMIT 1
`, scopeJoin, strings.Join(clauses, " AND "))
}
