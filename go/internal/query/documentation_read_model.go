// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/docs"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// DocumentationFindings returns durable documentation findings from fact_records.
func (cr *ContentReader) DocumentationFindings(
	ctx context.Context,
	filter documentationFindingFilter,
) (documentationFindingListReadModel, error) {
	if cr == nil || cr.db == nil {
		return documentationFindingListReadModel{}, nil
	}
	ctx, span := cr.tracer.Start(
		ctx, "postgres.query",
		trace.WithAttributes(
			attribute.String("db.system", "postgresql"),
			attribute.String("db.operation", "list_documentation_findings"),
			attribute.String("db.sql.table", "fact_records"),
		),
	)
	defer span.End()

	query, args := buildDocumentationFindingsSQL(filter)
	rows, err := cr.db.QueryContext(ctx, query, args...)
	if err != nil {
		span.RecordError(err)
		return documentationFindingListReadModel{}, fmt.Errorf("query documentation findings: %w", err)
	}
	defer func() { _ = rows.Close() }()

	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	findings := make([]map[string]any, 0, limit)
	var disclosure sourceACLDisclosureCounts
	for rows.Next() {
		payload, err := scanJSONPayload(rows)
		if err != nil {
			span.RecordError(err)
			return documentationFindingListReadModel{}, fmt.Errorf("query documentation findings: %w", err)
		}
		// Honest source-ACL disclosure (#2164 USER-APPROVED policy): instead of
		// silently dropping a finding the caller cannot read, surface it with an
		// access-denied/partial/stale disposition and the protected content
		// withheld. The binary per-caller read decision is the authoritative
		// authorization axis; the bounded source_acl_state drives the
		// partial/stale/missing markers. A missing source is disclosed as missing
		// (callers treat it as empty). The existing freshness/truth labels (#2138)
		// are preserved and never collapsed into the permission error.
		readable := binaryReadableFromPermissions(payload)
		if readable {
			// Only attach the evidence-packet URL for rows whose content is not
			// withheld; the URL points at the protected packet body.
			ensureEvidencePacketURL(payload)
		}
		disp := applySourceACLDisclosure(payload, readable)
		disclosure.record(disp.disposition)
		findings = append(findings, payload)
	}
	disclosure.annotateSpan(span)
	if err := rows.Err(); err != nil {
		span.RecordError(err)
		return documentationFindingListReadModel{}, fmt.Errorf("query documentation findings: %w", err)
	}
	if err := rows.Close(); err != nil {
		span.RecordError(err)
		return documentationFindingListReadModel{}, fmt.Errorf("close documentation findings rows: %w", err)
	}
	nextCursor := ""
	if len(findings) > limit {
		findings = findings[:limit]
		nextCursor = strconv.Itoa(filter.Offset + limit)
	}
	readModel := documentationFindingListReadModel{Findings: findings, NextCursor: nextCursor}
	if querycontract.DocumentationTargetScopeHasSelector(querycontract.DocumentationTargetScopeFromFindingFilter(filter)) {
		relatedFacts, truncated, err := cr.documentationTargetFacts(ctx, filter)
		if err != nil {
			span.RecordError(err)
			return documentationFindingListReadModel{}, err
		}
		readModel.RelatedFacts = relatedFacts
		readModel.Coverage = documentationTargetCoverageFromFacts(filter, findings, relatedFacts, truncated)
		if readModel.Coverage.FindingsReturned == 0 && readModel.Coverage.TargetFactCount == 0 {
			sourceOnlyCoverage, err := cr.documentationSourceOnlySummary(ctx, filter)
			if err != nil {
				span.RecordError(err)
				return documentationFindingListReadModel{}, err
			}
			readModel.Coverage.SourceOnlyCount = sourceOnlyCoverage.SourceOnlyCount
			readModel.Coverage.SourceOnlyFactKinds = sourceOnlyCoverage.SourceOnlyFactKinds
		}
		readModel.MissingEvidence = querycontract.DocumentationMissingEvidenceForTarget(readModel.Coverage)
	}
	stateRows := readModel.Findings
	if len(stateRows) == 0 {
		stateRows = readModel.RelatedFacts
	}
	state, err := cr.documentationFactPageState(ctx, span, documentationFactFilter{
		ScopeID: filter.ScopeID, GenerationID: filter.GenerationID,
		AllowedRepositoryIDs: filter.AllowedRepositoryIDs,
		AllowedScopeIDs:      filter.AllowedScopeIDs,
	}, stateRows)
	if err != nil {
		return documentationFindingListReadModel{}, err
	}
	readModel.Binding = state.Binding
	readModel.Freshness = state.Freshness
	readModel.EmptyReason = state.EmptyReason
	return readModel, nil
}

// DocumentationFacts returns collected documentation facts from fact_records.
func (cr *ContentReader) DocumentationFacts(
	ctx context.Context,
	filter documentationFactFilter,
) (documentationFactListReadModel, error) {
	if cr == nil || cr.db == nil {
		return documentationFactListReadModel{}, nil
	}
	ctx, span := cr.tracer.Start(
		ctx, "postgres.query",
		trace.WithAttributes(
			attribute.String("db.system", "postgresql"),
			attribute.String("db.operation", "list_documentation_facts"),
			attribute.String("db.sql.table", "fact_records"),
		),
	)
	defer span.End()

	// A name-form repository resolves to its scope before SQL is built, so
	// the read below binds through that scope's active generation instead of
	// probing every ingestion scope (#7098). An unresolved filter keeps the
	// current SQL unchanged.
	if resolved, ok := resolveDocumentationRepositoryScope(ctx, cr.db, filter); ok {
		filter = resolved
		span.SetAttributes(attribute.Bool("eshu.documentation.repo_scope_resolved", true))
	}

	query, args := buildDocumentationFactsSQL(filter)
	rows, err := cr.db.QueryContext(ctx, query, args...)
	if err != nil {
		span.RecordError(err)
		return documentationFactListReadModel{}, fmt.Errorf("query documentation facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	factRows := make([]map[string]any, 0, limit)
	for rows.Next() {
		payload, err := scanJSONPayload(rows)
		if err != nil {
			span.RecordError(err)
			return documentationFactListReadModel{}, fmt.Errorf("query documentation facts: %w", err)
		}
		factRows = append(factRows, payload)
	}
	if err := rows.Err(); err != nil {
		span.RecordError(err)
		return documentationFactListReadModel{}, fmt.Errorf("query documentation facts: %w", err)
	}
	nextCursor := ""
	if len(factRows) > limit {
		factRows = factRows[:limit]
		nextCursor = strconv.Itoa(filter.Offset + limit)
	}
	// The page rows are closed before the label lookup so the connection is
	// free for it.
	if err := rows.Close(); err != nil {
		span.RecordError(err)
		return documentationFactListReadModel{}, fmt.Errorf("query documentation facts: %w", err)
	}
	state, err := cr.documentationFactPageState(ctx, span, filter, factRows)
	if err != nil {
		return documentationFactListReadModel{}, err
	}
	return documentationFactListReadModel{
		Facts:       factRows,
		NextCursor:  nextCursor,
		Binding:     state.Binding,
		Freshness:   state.Freshness,
		EmptyReason: state.EmptyReason,
	}, nil
}

const (
	// documentationFactActiveScopeJoinSQL carries both the active-generation
	// bind and, for a scoped token, the scope payload the authorization
	// predicates read.
	documentationFactActiveScopeJoinSQL = "\nJOIN ingestion_scopes ON ingestion_scopes.scope_id = fact_records.scope_id" +
		" AND ingestion_scopes.active_generation_id = fact_records.generation_id"
	// documentationFactActiveProbeClause probes each candidate row's scope by
	// primary key without turning the probe into a join, so the ordered scan and
	// its early stop survive.
	documentationFactActiveProbeClause = "(SELECT s.active_generation_id FROM ingestion_scopes s" +
		" WHERE s.scope_id = fact_records.scope_id) = fact_records.generation_id"
)

// DocumentationEvidencePacket returns the latest packet for one finding.
func (cr *ContentReader) DocumentationEvidencePacket(
	ctx context.Context,
	findingID string,
) (documentationEvidencePacketReadModel, error) {
	return cr.DocumentationEvidencePacketWithFilter(ctx, documentationEvidencePacketFilter{FindingID: findingID})
}

// DocumentationEvidencePacketFreshness returns freshness metadata for one packet.
func (cr *ContentReader) DocumentationEvidencePacketFreshness(
	ctx context.Context,
	packetID string,
	savedPacketVersion string,
) (documentationEvidencePacketFreshnessReadModel, error) {
	return cr.DocumentationEvidencePacketFreshnessWithFilter(ctx, documentationEvidencePacketFreshnessFilter{
		PacketID:           packetID,
		SavedPacketVersion: savedPacketVersion,
	})
}

func buildDocumentationFindingsSQL(filter documentationFindingFilter) (string, []any) {
	args := []any{}
	// The per-caller content-visibility predicates (viewer_can_read_source,
	// source_acl_evaluated, permission_decision) are intentionally NOT applied as
	// a silent SQL drop anymore (#2164 USER-APPROVED disclosure policy). Rows that
	// fail those predicates are returned with content withheld and an access-denied
	// disposition so a reader can distinguish "no evidence" from "evidence exists
	// but is denied/partial/stale," instead of being filtered to clean "nothing
	// found." Withholding is enforced in Go by applyDocumentationFindingDisclosure;
	// the cross-tenant authorization clause below is a distinct boundary and stays.
	clauses := []string{
		"fact_records.fact_kind = '" + docs.FindingFactKind + "'",
		"fact_records.domain_family = 'documentation'",
		"fact_records.is_tombstone = FALSE",
	}
	addColumnFilter := func(field string, value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		args = append(args, value)
		clauses = append(clauses, fmt.Sprintf("%s = $%d", field, len(args)))
	}
	addPayloadFilter := func(field string, value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		args = append(args, value)
		clauses = append(clauses, fmt.Sprintf("fact_records.payload->>'%s' = $%d", field, len(args)))
	}
	addColumnFilter("fact_records.scope_id", filter.ScopeID)
	scopeParam := len(args)
	addColumnFilter("fact_records.generation_id", filter.GenerationID)
	repository := strings.TrimSpace(filter.Repository)
	if repository != "" {
		args = append(args, repository)
		sourceRepoPredicate := fmt.Sprintf("ingestion_scopes.payload->>'repo' = $%d", len(args))
		targetPredicate, nextArgs := documentationTargetPredicate(
			args,
			"fact_records.payload",
			querycontract.DocumentationTargetRefsFromFindingFilter(filter),
		)
		args = nextArgs
		if targetPredicate == "" {
			clauses = append(clauses, sourceRepoPredicate)
		} else {
			clauses = append(clauses, "("+sourceRepoPredicate+" OR "+targetPredicate+")")
		}
	} else {
		clauses, args = appendDocumentationTargetClause(
			clauses,
			args,
			"fact_records.payload",
			querycontract.DocumentationTargetRefsFromFindingFilter(filter),
		)
	}
	addPayloadFilter("finding_type", filter.FindingType)
	addPayloadFilter("source_id", filter.SourceID)
	addPayloadFilter("document_id", filter.DocumentID)
	addPayloadFilter("status", filter.Status)
	addPayloadFilter("truth_level", filter.TruthLevel)
	addPayloadFilter("freshness_state", filter.FreshnessState)
	clauses, args = appendDocumentationMetadataFilters(clauses, args, filter.SourceSystem, filter.SpaceKey, filter.DocumentClass)
	if filter.UpdatedSince != nil {
		args = append(args, *filter.UpdatedSince)
		clauses = append(clauses, fmt.Sprintf("fact_records.observed_at >= $%d", len(args)))
	}
	clauses, args = appendDocumentationAuthorizationClause(
		clauses,
		args,
		"fact_records",
		"ingestion_scopes",
		filter.AllowedRepositoryIDs,
		filter.AllowedScopeIDs,
	)
	activeJoin := false
	if strings.TrimSpace(filter.GenerationID) == "" {
		switch {
		case scopeParam > 0:
			clauses = append(clauses, documentationActiveScopeClause(scopeParam))
		case len(args) > 0:
			activeJoin = true
		default:
			clauses = append(clauses, documentationFactActiveProbeClause)
		}
	}
	scopeJoin := "\nLEFT JOIN ingestion_scopes ON ingestion_scopes.scope_id = fact_records.scope_id"
	if activeJoin {
		scopeJoin = documentationFactActiveScopeJoinSQL
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	args = append(args, limit+1, filter.Offset)
	return fmt.Sprintf(`
SELECT fact_records.payload
    || jsonb_build_object('scope_id', fact_records.scope_id, 'generation_id', fact_records.generation_id)
    || CASE
        WHEN ingestion_scopes.payload ? 'repo'
            THEN jsonb_build_object('repo', ingestion_scopes.payload->>'repo')
        ELSE '{}'::jsonb
    END AS payload
FROM fact_records%s
WHERE %s
ORDER BY fact_records.observed_at DESC, fact_records.fact_id DESC
LIMIT $%d OFFSET $%d
`, scopeJoin, strings.Join(clauses, " AND "), len(args)-1, len(args)), args
}

// documentationActiveScopeClause binds a named scope to its active generation
// before ordering and pagination.
func documentationActiveScopeClause(scopeParam int) string {
	return fmt.Sprintf(
		"fact_records.generation_id = (SELECT active_generation_id FROM ingestion_scopes WHERE scope_id = $%d)",
		scopeParam,
	)
}

func buildDocumentationFactsSQL(filter documentationFactFilter) (string, []any) {
	args := []any{}
	clauses := []string{
		"fact_records.is_tombstone = FALSE",
	}
	addColumnFilter := func(field string, value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		args = append(args, value)
		clauses = append(clauses, fmt.Sprintf("%s = $%d", field, len(args)))
	}
	addPayloadFilter := func(field string, value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		args = append(args, value)
		clauses = append(clauses, fmt.Sprintf("fact_records.payload->>'%s' = $%d", field, len(args)))
	}
	bindingForm := documentationFactBindingForm(filter)
	targetRefs := querycontract.DocumentationTargetRefsFromFactFilter(filter)
	trimmedKind := strings.TrimSpace(filter.FactKind)
	splitTargetUnion := trimmedKind == "" &&
		bindingForm == documentationFactBindingActiveJoin &&
		len(targetRefs) > 0
	if trimmedKind == docs.SourceFactKind {
		// A literal, not a parameter: a generic plan cannot prove the
		// documentation_source partial index predicate from `fact_kind = $n`,
		// so a parameterized source page loses the ordered early stop that
		// index gives it (#7128). The value is the package constant, never
		// caller input.
		clauses = append(clauses, "fact_records.fact_kind = '"+docs.SourceFactKind+"'", "fact_records.domain_family = 'documentation'")
	} else if kind, ok := documentationLiteralCollectedFactKind(filter.FactKind); ok &&
		bindingForm == documentationFactBindingActiveJoin &&
		len(targetRefs) > 0 {
		// Same literal rule for an anchor-only read over a GIN-covered kind
		// that carries a payload containment predicate (#7098): only a
		// literal kind lets a generic plan prove the partial GIN predicate
		// instead of heap-scanning behind the join. Every other read keeps
		// the predicate it always had, including the parameterized shape the
		// #7128 arg contract pins for scope-bound reads.
		clauses = append(clauses, "fact_records.fact_kind = '"+kind+"'", "fact_records.domain_family = 'documentation'")
	} else if trimmedKind != "" {
		addColumnFilter("fact_records.fact_kind", filter.FactKind)
		// The parameterized kind is a single Go-known value, so its exact
		// partition family is a literal too. An unmapped kind stays
		// unpruned rather than risking a false prune (#11944).
		if family, err := facts.DomainFamilyForFactKind(trimmedKind); err == nil {
			clauses = append(clauses, "fact_records.domain_family = '"+family+"'")
		}
	} else if !splitTargetUnion {
		clauses = append(clauses, "fact_records.fact_kind IN ("+documentationCollectedFactKindSQLList()+")", "fact_records.domain_family = 'documentation'")
	}
	addColumnFilter("fact_records.scope_id", filter.ScopeID)
	scopeArg := len(args)
	switch bindingForm {
	case documentationFactBindingExplicit:
		// An explicit generation keeps the exact read it always had, whatever
		// its lifecycle status; the handler labels it (#7128).
		addColumnFilter("fact_records.generation_id", filter.GenerationID)
	case documentationFactBindingActiveScope:
		// The scalar subquery is a constant to the planner, so the read walks
		// fact_records_scope_generation_keyset_idx backward in ORDER BY order
		// and stops after LIMIT rows. It reuses the scope_id parameter.
		clauses = append(clauses, fmt.Sprintf(
			"fact_records.generation_id = (SELECT active_generation_id FROM ingestion_scopes WHERE scope_id = $%d)",
			scopeArg,
		))
	case documentationFactBindingActiveProbe:
		clauses = append(clauses, documentationFactActiveProbeClause)
	}
	clauses, args = appendDocumentationTargetClause(
		clauses,
		args,
		"fact_records.payload",
		targetRefs,
	)
	addPayloadFilter("source_id", filter.SourceID)
	addPayloadFilter("document_id", filter.DocumentID)
	addPayloadFilter("section_id", filter.SectionID)
	clauses, args = appendDocumentationMetadataFilters(clauses, args, filter.SourceSystem, filter.SpaceKey, filter.DocumentClass)
	if q := strings.TrimSpace(filter.Query); q != "" {
		escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.ToLower(q))
		args = append(args, "%"+escaped+"%")
		clauses = append(clauses, fmt.Sprintf(`LOWER(
			COALESCE(fact_records.payload->>'display_name', '') || ' ' ||
			COALESCE(fact_records.payload->>'title', '') || ' ' ||
			COALESCE(fact_records.payload->>'heading_text', '') || ' ' ||
			COALESCE(fact_records.payload->>'content', '') || ' ' ||
			COALESCE(fact_records.payload->>'target_uri', '')
		) LIKE $%d ESCAPE '\'`, len(args)))
	}
	if filter.UpdatedSince != nil {
		args = append(args, *filter.UpdatedSince)
		clauses = append(clauses, fmt.Sprintf("fact_records.observed_at >= $%d", len(args)))
	}
	clauses, args = appendDocumentationAuthorizationClause(
		clauses,
		args,
		"fact_records",
		"ingestion_scopes",
		filter.AllowedRepositoryIDs,
		filter.AllowedScopeIDs,
	)
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	scopeJoin := ""
	switch {
	case bindingForm == documentationFactBindingActiveJoin:
		// One INNER JOIN carries both the active-generation bind and, for a
		// scoped token, the payload the authorization predicates read.
		scopeJoin = documentationFactActiveScopeJoinSQL
	case documentationAuthorizationApplies(filter.AllowedRepositoryIDs, filter.AllowedScopeIDs):
		scopeJoin = "\nLEFT JOIN ingestion_scopes ON ingestion_scopes.scope_id = fact_records.scope_id"
	}
	if splitTargetUnion {
		return buildDocumentationFactsTargetUnionSQL(clauses, scopeJoin, args, limit, filter.Offset)
	}
	if documentationFactsUsesFleetLateral(bindingForm, targetRefs, filter) {
		return buildDocumentationFactsFleetLateralSQL(clauses, args, limit, filter.Offset)
	}
	args = append(args, limit+1, filter.Offset)
	return fmt.Sprintf(`
SELECT jsonb_build_object(
    'fact_id', fact_records.fact_id,
    'fact_kind', fact_records.fact_kind,
    'scope_id', fact_records.scope_id,
    'generation_id', fact_records.generation_id,
    'source_system', fact_records.source_system,
    'source_uri', fact_records.source_uri,
    'source_record_id', fact_records.source_record_id,
    'observed_at', fact_records.observed_at,
    'payload', fact_records.payload
) AS payload
FROM fact_records
%s
WHERE %s
ORDER BY fact_records.observed_at DESC, fact_records.fact_id DESC
LIMIT $%d OFFSET $%d
`, scopeJoin, strings.Join(clauses, " AND "), len(args)-1, len(args)), args
}
