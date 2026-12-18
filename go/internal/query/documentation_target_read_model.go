// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts/docs"
	"github.com/eshu-hq/eshu/go/internal/facts/semantic"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const documentationTargetFactPreviewLimit = 10

// The target readback types are aliases onto querycontract, so this package's
// call sites keep their unexported spelling while a ContentStore double
// outside package query can still name them (#6060).
type (
	documentationTargetScope     = querycontract.DocumentationTargetScope
	documentationTargetCoverage  = querycontract.DocumentationTargetCoverage
	documentationMissingEvidence = querycontract.DocumentationMissingEvidence
)

func documentationFindingsResponse(
	readModel documentationFindingListReadModel, filter documentationFindingFilter,
) map[string]any {
	findings := readModel.Findings
	if findings == nil {
		findings = []map[string]any{}
	}
	hasMore := strings.TrimSpace(readModel.NextCursor) != ""
	var nextArgs map[string]any
	if hasMore {
		nextArgs = map[string]any{"cursor": readModel.NextCursor}
	}
	pageMeta := pagination.CursorLowerBound(
		len(findings),
		filter.Limit,
		strings.TrimSpace(filter.Cursor) != "",
		hasMore,
		nextArgs,
		"",
	)
	body := map[string]any{
		"findings":           findings,
		"count":              len(findings),
		"limit":              filter.Limit,
		"truncated":          hasMore,
		"next_cursor":        readModel.NextCursor,
		"pagination":         pageMeta,
		"states":             documentationGenerationReadStates(len(findings) == 0, "no_documentation_findings", readModel.EmptyReason),
		"generation_binding": documentationGenerationBindingResponse(filter.GenerationID, readModel.Binding),
	}
	if !documentationFindingListHasTargetReadback(readModel) {
		return body
	}
	relatedFacts := readModel.RelatedFacts
	if relatedFacts == nil {
		relatedFacts = []map[string]any{}
	}
	missingEvidence := readModel.MissingEvidence
	if missingEvidence == nil {
		missingEvidence = []documentationMissingEvidence{}
	}
	body["coverage"] = readModel.Coverage
	body["related_facts"] = relatedFacts
	body["missing_evidence"] = missingEvidence
	return body
}

func documentationGenerationBindingResponse(
	generationID string, binding querycontract.DocumentationFactGenerationBinding,
) map[string]any {
	mode := querycontract.DocumentationFactBindingActive
	if strings.TrimSpace(generationID) != "" {
		mode = querycontract.DocumentationFactBindingExplicit
	}
	return map[string]any{
		"mode": mode, "generation_id": binding.GenerationID, "is_active": binding.IsActive,
	}
}

func documentationGenerationReadStates(missing bool, missingState, emptyReason string) []string {
	if !missing {
		return []string{}
	}
	states := []string{missingState}
	switch emptyReason {
	case querycontract.DocumentationFactEmptyScopeNotFound, querycontract.DocumentationFactEmptyNoActiveGeneration:
		states = append(states, emptyReason)
	}
	return states
}

// documentationFindingListHasTargetReadback reports whether the read model
// carries a target readback worth emitting. It is a function rather than a
// method because documentationFindingListReadModel is now an alias onto
// querycontract, and Go only allows methods in the package that declares the
// type.
func documentationFindingListHasTargetReadback(m documentationFindingListReadModel) bool {
	return querycontract.DocumentationTargetScopeHasSelector(m.Coverage.Target) ||
		m.Coverage.TargetFactCount > 0 ||
		m.Coverage.SourceOnlyCount > 0 ||
		len(m.RelatedFacts) > 0 ||
		len(m.MissingEvidence) > 0
}

// querycontract.DocumentationTargetScopeHasSelector reports whether the scope names anything
// to anchor a readback to. TargetKind alone does not count: a kind with no id
// selects every target of that kind, which is not an anchor. It is a function
// for the same aliasing reason as the readback check above.

func documentationTargetPredicate(args []any, payloadExpr string, refs []querycontract.DocumentationTargetRef) (string, []any) {
	predicates := []string{}
	for _, ref := range refs {
		for _, contains := range documentationTargetContainsPayloads(ref) {
			args = append(args, contains)
			predicates = append(predicates, fmt.Sprintf("%s @> $%d::jsonb", payloadExpr, len(args)))
		}
	}
	if len(predicates) == 0 {
		return "", args
	}
	return "(" + strings.Join(predicates, " OR ") + ")", args
}

func appendDocumentationTargetClause(
	clauses []string,
	args []any,
	payloadExpr string,
	refs []querycontract.DocumentationTargetRef,
) ([]string, []any) {
	predicate, args := documentationTargetPredicate(args, payloadExpr, refs)
	if predicate == "" {
		return clauses, args
	}
	return append(clauses, predicate), args
}

func documentationTargetContainsPayloads(ref querycontract.DocumentationTargetRef) []string {
	contains := []map[string]any{
		{"candidate_refs": []map[string]string{documentationTargetRefObject(ref, "kind", "id")}},
		{"evidence_refs": []map[string]string{documentationTargetRefObject(ref, "kind", "id")}},
		{"linked_entities": []map[string]string{documentationTargetRefObject(ref, "entity_type", "entity_id")}},
	}
	out := make([]string, 0, len(contains))
	for _, value := range contains {
		raw, err := json.Marshal(value)
		if err != nil {
			continue
		}
		out = append(out, string(raw))
	}
	return out
}

func documentationTargetRefObject(ref querycontract.DocumentationTargetRef, kindKey, idKey string) map[string]string {
	out := map[string]string{idKey: ref.ID}
	if ref.Kind != "" {
		out[kindKey] = ref.Kind
	}
	return out
}

func documentationTargetCoverageFromFacts(
	filter documentationFindingFilter,
	findings []map[string]any,
	relatedFacts []map[string]any,
	truncated bool,
) documentationTargetCoverage {
	kinds := map[string]int{}
	for _, fact := range relatedFacts {
		kind := stringFromMap(fact, "fact_kind")
		if kind == "" {
			continue
		}
		kinds[kind]++
	}
	return documentationTargetCoverage{
		Target:           querycontract.DocumentationTargetScopeFromFindingFilter(filter),
		FindingsReturned: documentationTargetFindingsReturned(filter, findings),
		TargetFactCount:  len(relatedFacts),
		TargetFactKinds:  kinds,
		Truncated:        truncated,
	}
}

func documentationTargetFindingsReturned(filter documentationFindingFilter, findings []map[string]any) int {
	if !querycontract.DocumentationFindingFilterHasExplicitTarget(filter) {
		return len(findings)
	}
	refs := querycontract.DocumentationTargetRefsFromFindingFilter(filter)
	if len(refs) == 0 {
		return len(findings)
	}
	count := 0
	for _, finding := range findings {
		if querycontract.DocumentationPayloadMatchesTargetRefs(finding, refs) {
			count++
		}
	}
	return count
}

func (cr *ContentReader) documentationTargetFacts(
	ctx context.Context,
	filter documentationFindingFilter,
) ([]map[string]any, bool, error) {
	if cr == nil || cr.db == nil ||
		!querycontract.DocumentationTargetScopeHasSelector(querycontract.DocumentationTargetScopeFromFindingFilter(filter)) {
		return nil, false, nil
	}
	ctx, span := cr.tracer.Start(
		ctx, "postgres.query",
		trace.WithAttributes(
			attribute.String("db.system", "postgresql"),
			attribute.String("db.operation", "list_documentation_target_facts"),
			attribute.String("db.sql.table", "fact_records"),
		),
	)
	defer span.End()

	query, args := buildDocumentationTargetFactsSQL(filter)
	rows, err := cr.db.QueryContext(ctx, query, args...)
	if err != nil {
		span.RecordError(err)
		return nil, false, fmt.Errorf("query documentation target facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	limit := documentationTargetFactLimit(filter.Limit)
	factRows := make([]map[string]any, 0, limit)
	for rows.Next() {
		payload, err := scanJSONPayload(rows)
		if err != nil {
			span.RecordError(err)
			return nil, false, fmt.Errorf("query documentation target facts: %w", err)
		}
		factRows = append(factRows, payload)
	}
	if err := rows.Err(); err != nil {
		span.RecordError(err)
		return nil, false, fmt.Errorf("query documentation target facts: %w", err)
	}
	truncated := len(factRows) > limit
	if truncated {
		factRows = factRows[:limit]
	}
	return factRows, truncated, nil
}

// documentationTargetFactSelect projects one fact row into the JSON object the
// target readback scans. It is shared by every branch of the target-facts
// statement so the branches cannot drift apart.
const documentationTargetFactSelect = `jsonb_build_object(
    'fact_id', fact_records.fact_id,
    'fact_kind', fact_records.fact_kind,
    'scope_id', fact_records.scope_id,
    'generation_id', fact_records.generation_id,
    'source_system', fact_records.source_system,
    'source_uri', fact_records.source_uri,
    'source_record_id', fact_records.source_record_id,
    'observed_at', fact_records.observed_at,
    'payload', fact_records.payload
)`

// documentationTargetFactsParts is the filter-derived shape shared by every
// branch of the target-facts statement: the non-kind WHERE clauses, the bound
// arguments (without the trailing limit), the optional ACL join, and the row
// limit. Only the fact_kind predicate differs between branches.
type documentationTargetFactsParts struct {
	// clauses are the WHERE conjuncts common to every branch: the tombstone
	// filter, the column and payload filters, the target ref containment
	// predicate, and the ACL clause.
	clauses []string
	// args are the positional arguments the clauses reference, in order.
	args []any
	// scopeJoin is the ingestion_scopes join, empty unless an ACL applies.
	scopeJoin string
	// limit is the bounded row count the read returns (before the +1 sentinel
	// that reports truncation).
	limit int
}

// newDocumentationTargetFactsParts derives the shared statement parts from a
// finding filter.
func newDocumentationTargetFactsParts(filter documentationFindingFilter) documentationTargetFactsParts {
	args := []any{}
	clauses := []string{"fact_records.is_tombstone = FALSE"}
	addColumnFilter := func(column, value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		args = append(args, value)
		clauses = append(clauses, fmt.Sprintf("%s = $%d", column, len(args)))
	}
	addPayloadFilter := func(field, value string) {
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
	if strings.TrimSpace(filter.GenerationID) == "" && scopeParam > 0 {
		clauses = append(clauses, documentationActiveScopeClause(scopeParam))
	}
	addPayloadFilter("source_id", filter.SourceID)
	addPayloadFilter("document_id", filter.DocumentID)
	clauses, args = appendDocumentationTargetClause(
		clauses,
		args,
		"fact_records.payload",
		querycontract.DocumentationTargetRefsFromFindingFilter(filter),
	)
	clauses, args = appendDocumentationAuthorizationClause(
		clauses,
		args,
		"fact_records",
		"ingestion_scopes",
		filter.AllowedRepositoryIDs,
		filter.AllowedScopeIDs,
	)
	scopeJoin := ""
	if strings.TrimSpace(filter.GenerationID) == "" && scopeParam == 0 {
		scopeJoin = documentationFactActiveScopeJoinSQL
	} else if documentationAuthorizationApplies(filter.AllowedRepositoryIDs, filter.AllowedScopeIDs) {
		scopeJoin = "\nLEFT JOIN ingestion_scopes ON ingestion_scopes.scope_id = fact_records.scope_id"
	}
	return documentationTargetFactsParts{
		clauses:   clauses,
		args:      args,
		scopeJoin: scopeJoin,
		limit:     documentationTargetFactLimit(filter.Limit),
	}
}

// documentationDomainFamilyClause is the #11944 partition-pruning
// predicate shared by every target-facts branch below. Every branch kind
// (the collected documentation kinds and
// semantic.documentation_observation) maps to the documentation family in
// facts.DomainFamilyForFactKind, so one literal family per branch scan is
// exact and can never false-prune.
const documentationDomainFamilyClause = "fact_records.domain_family = 'documentation'"

// documentationCollectedTargetIndexedKindsClause is the fact_kind predicate
// matching the partial GIN index
// fact_records_documentation_collected_target_refs_idx (migration 196).
var documentationCollectedTargetIndexedKindsClause = "fact_records.fact_kind IN ('" +
	docs.DocumentFactKind + "', '" +
	docs.SectionFactKind + "', '" +
	docs.LinkFactKind + "')"

// documentationTargetIndexedKindsClause is the fact_kind predicate of the
// indexed branch. Every kind it names is also named by the partial GIN index
// fact_records_documentation_target_refs_idx, so together with
// is_tombstone = FALSE Postgres can prove the index covers the branch. Adding
// a kind here that the index predicate lacks silently disables the index (#7126).
var documentationTargetIndexedKindsClause = "fact_records.fact_kind IN ('" +
	docs.EntityMentionFactKind + "', '" +
	docs.ClaimCandidateFactKind + "')"

// documentationTargetSemanticKindClause is the fact_kind predicate of the
// semantic branch. semantic.documentation_observation is deliberately absent
// from the GIN index predicate, so it is read by its own bounded branch rather
// than widening the indexed branch's kind list.
var documentationTargetSemanticKindClause = "fact_records.fact_kind = '" +
	semantic.SemanticDocumentationObservationFactKind + "'"

// documentationSourceKindClause is the fact_kind predicate matching
// fact_records_documentation_sources_observed_idx. Git documentation collectors
// attach linked_entities to documentation_source facts, so target-ref reads
// keep this bounded branch rather than dropping source rows (#11825).
var documentationSourceKindClause = "fact_records.fact_kind = '" +
	docs.SourceFactKind + "'"

// documentationFactsTargetUnionKindClauses partitions the 7 collected
// documentation fact kinds by partial index so each branch of an active_join
// target-ref facts read proves its partial index in literal and generic plans
// alike (#11825).
var documentationFactsTargetUnionKindClauses = []string{
	documentationCollectedTargetIndexedKindsClause,
	documentationTargetIndexedKindsClause,
	documentationTargetSemanticKindClause,
	documentationSourceKindClause,
}

// buildDocumentationFactsTargetUnionSQL splits an active_join target-ref
// documentation-facts read across the four disjoint partial-index branches
// (#11825). Each branch is ordered and bounded to limit+offset+1 rows so the
// outer ORDER BY ... LIMIT $outerLimit OFFSET $offset returns the exact same
// page as the legacy single-statement 7-kind IN (...) read while allowing
// Postgres to use every partial GIN index.
func buildDocumentationFactsTargetUnionSQL(
	sharedClauses []string,
	scopeJoin string,
	args []any,
	limit int,
	offset int,
) (string, []any) {
	if offset < 0 {
		offset = 0
	}
	branchLimit := math.MaxInt
	if offset <= math.MaxInt-limit-1 {
		branchLimit = limit + offset + 1
	}
	args = append(args, branchLimit, limit+1, offset)
	branchLimitParam := len(args) - 2
	outerLimitParam := len(args) - 1
	offsetParam := len(args)

	branches := make([]string, 0, len(documentationFactsTargetUnionKindClauses))
	for _, kindClause := range documentationFactsTargetUnionKindClauses {
		clauses := append([]string{kindClause, documentationDomainFamilyClause}, sharedClauses...)
		branches = append(branches, fmt.Sprintf(
			`(SELECT %s AS payload, fact_records.observed_at AS observed_at, fact_records.fact_id AS fact_id
FROM fact_records%s
WHERE %s
ORDER BY fact_records.observed_at DESC, fact_records.fact_id DESC
LIMIT $%d)`,
			documentationTargetFactSelect,
			scopeJoin,
			strings.Join(clauses, " AND "),
			branchLimitParam,
		))
	}
	return fmt.Sprintf(`
SELECT documentation_facts.payload
FROM (
%s
) AS documentation_facts
ORDER BY documentation_facts.observed_at DESC, documentation_facts.fact_id DESC
LIMIT $%d OFFSET $%d
`, strings.Join(branches, "\nUNION ALL\n"), outerLimitParam, offsetParam), args
}

// documentationTargetFactsBranch renders one bounded, ordered branch of the
// target-facts statement. Each branch carries its own ORDER BY ... LIMIT so the
// planner can use the index for that branch and stop early.
func documentationTargetFactsBranch(kindClause string, parts documentationTargetFactsParts, limitParam int) string {
	clauses := append([]string{kindClause, documentationDomainFamilyClause}, parts.clauses...)
	return fmt.Sprintf(`(SELECT %s AS payload, fact_records.observed_at AS observed_at, fact_records.fact_id AS fact_id
FROM fact_records%s
WHERE %s
ORDER BY fact_records.observed_at DESC, fact_records.fact_id DESC
LIMIT $%d)`, documentationTargetFactSelect, parts.scopeJoin, strings.Join(clauses, " AND "), limitParam)
}

// buildDocumentationTargetFactsSQL builds the bounded target-facts read.
//
// The statement is the UNION ALL of two branches: one over the kinds the
// partial GIN index covers (so its payload containment predicate uses the
// index) and one over semantic.documentation_observation. Each branch is
// ordered and limited to limit+1 rows, and the outer ORDER BY ... LIMIT
// re-applies the same ordering and bound, so the result is row-for-row the one
// the earlier single-statement read returned. fact_id is the primary key and
// the two branches read disjoint fact kinds, so the ordering is total and no
// row can appear twice.
func buildDocumentationTargetFactsSQL(filter documentationFindingFilter) (string, []any) {
	parts := newDocumentationTargetFactsParts(filter)
	args := append(append([]any{}, parts.args...), parts.limit+1)
	limitParam := len(args)
	return fmt.Sprintf(`
SELECT target_facts.payload
FROM (
%s
UNION ALL
%s
) AS target_facts
ORDER BY target_facts.observed_at DESC, target_facts.fact_id DESC
LIMIT $%d
`,
		documentationTargetFactsBranch(documentationTargetIndexedKindsClause, parts, limitParam),
		documentationTargetFactsBranch(documentationTargetSemanticKindClause, parts, limitParam),
		limitParam,
	), args
}

func documentationTargetFactLimit(limit int) int {
	if limit <= 0 || limit > documentationTargetFactPreviewLimit {
		return documentationTargetFactPreviewLimit
	}
	return limit
}
