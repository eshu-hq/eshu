// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generic

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
)

const defaultNodeWritePhase = "generic_node"

// NodeWriteSpec declares the schema-validated node upsert shape for
// GenericNodeWriter.WriteNodes.
type NodeWriteSpec struct {
	// Label is the target Neo4j node label. Must satisfy graph.IsRegisteredLabel.
	Label string
	// IdentityKeys are the MERGE identity properties (for example ["uid"],
	// ["id"], or ["name", "path", "line_number"]). They must match one complete
	// uniqueness, node-key, or uid-lookup (Rationale) key group from
	// graph.IdentityKeyGroupsForLabel(Label).
	IdentityKeys []string
	// Properties lists mutable node property names to SET from each row,
	// excluding IdentityKeys and standardized provenance keys.
	Properties []string
	// PropertyDefaults optionally supplies typed zero values for omitted row
	// keys (such as "" or []string{}). Any declared property without a default
	// receives an explicit nil when omitted from a row.
	PropertyDefaults map[string]any
	// AliasIDToIdentityKey optionally sets `n.id = row.<IdentityKeys[0]>`
	// when "id" is not already an identity key or declared property, matching
	// CloudResourceNodeWriter's `SET r.id = row.uid`.
	AliasIDToIdentityKey bool
	// PreserveExistingScopeID emits a non-clobbering CASE expression for
	// n.scope_id so a row without a scope_id preserves the node's existing
	// scope_id, matching CloudResourceNodeWriter (#12427).
	PreserveExistingScopeID bool
	// PreserveForeignOwner makes the upsert touch only nodes this writer owns.
	// A node is owned when its evidence_source equals the row's and its
	// rule_pack equals the row's (both blank counts as equal). The statement
	// stamps properties and provenance with ON CREATE SET, and its ON MATCH SET
	// assigns each value only for an owned node, so a node another writer
	// created keeps its properties and provenance, and a scope-fenced
	// RetractNodesByScope under this writer's evidence_source never matches or
	// deletes it. Node creation is unaffected.
	PreserveForeignOwner bool
	// AdoptLegacyUnpackedOwner widens PreserveForeignOwner so a pre-migration
	// Tier-1 node carrying the exact same evidence_source and a NULL rule_pack
	// is adopted as owned on match (stamping row.rule_pack last in ON MATCH
	// SET) instead of being suppressed as foreign-owned. Only trusted
	// first-party embedded packs that explicitly opt in should set this; nodes
	// owned by any other evidence_source, any other non-empty rule_pack, or
	// bare-NULL unowned stubs remain protected unless AdoptUnownedStubOwner is
	// also set. Fails closed with ErrAdoptRequiresRulePack when the batch
	// Provenance has a blank RulePack.
	AdoptLegacyUnpackedOwner bool
	// AdoptUnownedStubOwner additionally widens PreserveForeignOwner (only when
	// AdoptLegacyUnpackedOwner is also true) so a bare-MERGE legacy stub node
	// carrying BOTH n.evidence_source IS NULL AND n.rule_pack IS NULL (such as
	// pre-migration CodeownerTeam stubs) is adopted on match. Fails closed if
	// set without PreserveForeignOwner and AdoptLegacyUnpackedOwner.
	AdoptUnownedStubOwner bool
	// Phase optionally overrides StatementMetadataPhaseKey for diagnostics.
	Phase string
}

// NodeRetractSpec declares the schema-validated node retract shape for
// GenericNodeWriter.RetractNodes and GenericNodeWriter.RetractNodesByScope.
type NodeRetractSpec struct {
	// Label is the target Neo4j node label. Must satisfy graph.IsRegisteredLabel.
	Label string
	// IdentityKeys are the MATCH identity properties used by RetractNodes.
	IdentityKeys []string
	// ScopeIDs fences deletion to nodes carrying `n.scope_id IN $scope_ids`.
	// Required for RetractNodesByScope; optional for identity-keyed
	// RetractNodes (where omitting it deletes proved-dead identities, matching
	// CloudResourceNodeWriter.RetractCloudResourceNodes).
	ScopeIDs []string
	// EvidenceSource fences deletion to nodes carrying
	// `n.evidence_source = $evidence_source`. Required for RetractNodesByScope.
	EvidenceSource string
	// RulePack optionally narrows deletion with `n.rule_pack = $rule_pack`.
	RulePack string
	// AdoptLegacyUnpackedOwner widens the RulePack retract predicate to
	// `coalesce(n.rule_pack, $rule_pack) = $rule_pack` (still fenced by
	// `n.evidence_source = $evidence_source`, never an OR) so pre-migration
	// Tier-1 nodes lacking rule_pack are cleaned up instead of leaking across
	// upgrades. Requires a non-empty RulePack (fails closed with
	// ErrAdoptRequiresRulePack otherwise).
	AdoptLegacyUnpackedOwner bool
	// OrphanOnly restricts deletion to nodes with no remaining relationships
	// (`NOT EXISTS { (n)--() }` + `DELETE n` instead of `DETACH DELETE n`), so
	// retracting one scope after deleting its own edges cannot cascade-delete
	// surviving relationships from another scope or writer on a shared node.
	OrphanOnly bool
	// GenerationID is recorded in statement metadata diagnostics.
	GenerationID string
	// Phase optionally overrides StatementMetadataPhaseKey for diagnostics.
	Phase string
}

type nodePropertyBinding struct {
	prop       string
	hasDefault bool
	defVal     any
}

type compiledNodeWritePlan struct {
	label                   string
	phase                   string
	cypher                  string
	countedCypher           string // owned-row count variant; set only for PreserveForeignOwner
	identityKeys            []string
	properties              []nodePropertyBinding
	preserveExistingScopeID bool
	rowCapacity             int
}

// GenericNodeWriter executes schema-validated batched node upserts and
// scope-fenced node retractions through the backend-neutral Executor seam.
type GenericNodeWriter struct {
	executor  sourcecypher.Executor
	batchSize int
	searchKey search.Dialect
	planCache sync.Map // string -> *compiledNodeWritePlan
}

// NewGenericNodeWriter returns a GenericNodeWriter backed by executor using
// the default Neo4j infra search key dialect (search.On). For production
// wiring, use NewGenericNodeWriterWithDialect.
func NewGenericNodeWriter(executor sourcecypher.Executor, batchSize int) *GenericNodeWriter {
	return newGenericNodeWriter(executor, batchSize, search.On)
}

// NewGenericNodeWriterWithDialect returns a GenericNodeWriter whose node
// upserts follow searchKey. It panics on an invalid dialect.
func NewGenericNodeWriterWithDialect(executor sourcecypher.Executor, batchSize int, searchKey search.Dialect) *GenericNodeWriter {
	search.MustDialect(searchKey, "NewGenericNodeWriterWithDialect")
	return newGenericNodeWriter(executor, batchSize, searchKey)
}

func newGenericNodeWriter(executor sourcecypher.Executor, batchSize int, searchKey search.Dialect) *GenericNodeWriter {
	return &GenericNodeWriter{
		executor:  executor,
		batchSize: resolveBatchSize(batchSize),
		searchKey: searchKey,
	}
}

func (w *GenericNodeWriter) compileNodeWritePlan(spec NodeWriteSpec) (*compiledNodeWritePlan, error) {
	// Fast cache hit only when PropertyDefaults is empty; specs with caller-supplied
	// default maps validate and build directly so default values are never aliased
	// across specs sharing the same key names.
	cacheKey := ""
	if len(spec.PropertyDefaults) == 0 {
		cacheKey = nodeWritePlanCacheKey(spec, w.searchKey)
		if cached, ok := w.planCache.Load(cacheKey); ok {
			return cached.(*compiledNodeWritePlan), nil
		}
	}

	if spec.AdoptLegacyUnpackedOwner && !spec.PreserveForeignOwner {
		return nil, fmt.Errorf("AdoptLegacyUnpackedOwner requires PreserveForeignOwner for label %q", spec.Label)
	}
	if spec.AdoptUnownedStubOwner && (!spec.PreserveForeignOwner || !spec.AdoptLegacyUnpackedOwner) {
		return nil, fmt.Errorf("AdoptUnownedStubOwner requires PreserveForeignOwner and AdoptLegacyUnpackedOwner for label %q", spec.Label)
	}

	if err := ValidateIdentityKeys(spec.Label, spec.IdentityKeys); err != nil {
		return nil, err
	}

	seenProps := make(map[string]struct{}, len(spec.Properties))
	bindings := make([]nodePropertyBinding, 0, len(spec.Properties))
	for _, prop := range spec.Properties {
		if err := ValidatePropertyName(prop); err != nil {
			return nil, err
		}
		if slices.Contains(spec.IdentityKeys, prop) {
			return nil, fmt.Errorf("node property %q duplicates an identity key for label %q", prop, spec.Label)
		}
		if isProvenanceProperty(prop) {
			return nil, fmt.Errorf("node property %q is a standardized provenance key stamped automatically", prop)
		}
		if _, dup := seenProps[prop]; dup {
			return nil, fmt.Errorf("duplicate node property %q for label %q", prop, spec.Label)
		}
		seenProps[prop] = struct{}{}
		defVal, hasDef := spec.PropertyDefaults[prop]
		if hasDef && isNestedMapValue(defVal) {
			return nil, fmt.Errorf("default value for node property %q must not be a nested map", prop)
		}
		bindings = append(bindings, nodePropertyBinding{
			prop:       prop,
			hasDefault: hasDef,
			defVal:     defVal,
		})
	}
	for defKey := range spec.PropertyDefaults {
		if _, ok := seenProps[defKey]; !ok {
			return nil, fmt.Errorf("property default %q is not declared in node spec properties", defKey)
		}
	}

	aliasID := spec.AliasIDToIdentityKey &&
		!slices.Contains(spec.IdentityKeys, "id") &&
		!slices.Contains(spec.Properties, "id")

	baseCypher := buildNodeUpsertCypher(spec.Label, spec.IdentityKeys, bindings, aliasID, spec.PreserveExistingScopeID, spec.PreserveForeignOwner, spec.AdoptLegacyUnpackedOwner, spec.AdoptUnownedStubOwner)
	finalCypher := search.Statement(w.searchKey, spec.Label, "n", baseCypher)

	phase := strings.TrimSpace(spec.Phase)
	if phase == "" {
		phase = defaultNodeWritePhase
	}

	countedCypher := ""
	if spec.PreserveForeignOwner {
		countedCypher = finalCypher + ownedNodeCountReturn
	}
	plan := &compiledNodeWritePlan{
		label:                   spec.Label,
		phase:                   phase,
		cypher:                  finalCypher,
		countedCypher:           countedCypher,
		identityKeys:            slices.Clone(spec.IdentityKeys),
		properties:              bindings,
		preserveExistingScopeID: spec.PreserveExistingScopeID,
		rowCapacity:             len(spec.IdentityKeys) + len(bindings) + len(provenanceProperties),
	}
	if cacheKey != "" {
		w.planCache.Store(cacheKey, plan)
	}
	return plan, nil
}

func nodeWritePlanCacheKey(spec NodeWriteSpec, dialect search.Dialect) string {
	var b strings.Builder
	b.Grow(len(spec.Label) + len(spec.Phase) + 32)
	b.WriteString(spec.Label)
	b.WriteByte('|')
	b.WriteString(strings.Join(spec.IdentityKeys, ","))
	b.WriteByte('|')
	b.WriteString(strings.Join(spec.Properties, ","))
	b.WriteByte('|')
	if spec.AliasIDToIdentityKey {
		b.WriteByte('1')
	} else {
		b.WriteByte('0')
	}
	if spec.PreserveExistingScopeID {
		b.WriteByte('1')
	} else {
		b.WriteByte('0')
	}
	b.WriteByte('|')
	b.WriteString(dialect.String())
	b.WriteByte('|')
	b.WriteString(spec.Phase)
	if spec.PreserveForeignOwner {
		b.WriteString("|own")
		if spec.AdoptLegacyUnpackedOwner {
			b.WriteString("|adopt")
			if spec.AdoptUnownedStubOwner {
				b.WriteString("|stub")
			}
		}
	}
	return b.String()
}

// ownedNodePredicate is true when the matched node was written by this writer:
// same evidence_source and same rule_pack as the incoming row. The ON MATCH
// assignments never write evidence_source or rule_pack (an owned node already
// equals the row), so the predicate reads values no earlier item changed.
const ownedNodePredicate = "n.evidence_source = row.evidence_source AND coalesce(n.rule_pack, '') = coalesce(row.rule_pack, '')"

// ownedNodeAdoptLegacyPredicate additionally treats a pre-migration Tier-1
// node carrying the exact same evidence_source with n.rule_pack IS NULL as
// owned when the incoming row carries a non-empty rule_pack. Bare-NULL unowned
// stubs are NOT matched here; see ownedNodeAdoptUnownedStubPredicate. The
// rule_pack upgrade assignment runs LAST in ON MATCH SET so every preceding
// property assignment observes the original values while foreign-owned and
// unowned nodes remain strictly untouched.
const ownedNodeAdoptLegacyPredicate = "(n.evidence_source = row.evidence_source AND (coalesce(n.rule_pack, '') = coalesce(row.rule_pack, '') OR (n.rule_pack IS NULL AND coalesce(row.rule_pack, '') <> '')))"

// ownedNodeAdoptUnownedStubPredicate additionally permits adopting a legacy
// bare-MERGE stub node carrying BOTH n.evidence_source IS NULL AND
// n.rule_pack IS NULL (for example retired CodeownerTeam stubs) when
// AdoptUnownedStubOwner is explicitly opted in. The evidence_source and
// rule_pack upgrade assignments run LAST in ON MATCH SET so every preceding
// property assignment observes the original values while foreign-owned nodes
// remain strictly untouched.
const ownedNodeAdoptUnownedStubPredicate = "((n.evidence_source = row.evidence_source AND (coalesce(n.rule_pack, '') = coalesce(row.rule_pack, '') OR (n.rule_pack IS NULL AND coalesce(row.rule_pack, '') <> ''))) OR (n.evidence_source IS NULL AND n.rule_pack IS NULL AND coalesce(row.rule_pack, '') <> ''))"

type nodeAssignment struct{ lhs, rhs string }

func buildNodeUpsertCypher(
	label string,
	identityKeys []string,
	properties []nodePropertyBinding,
	aliasID bool,
	preserveExistingScopeID bool,
	preserveForeignOwner bool,
	adoptLegacyUnpackedOwner bool,
	adoptUnownedStubOwner bool,
) string {
	var b strings.Builder
	b.Grow(256 + len(properties)*32)
	b.WriteString("UNWIND $rows AS row\nMERGE (n:")
	b.WriteString(label)
	b.WriteString(" {")
	for i, key := range identityKeys {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(key)
		b.WriteString(": row.")
		b.WriteString(key)
	}
	b.WriteString("})")

	var all []nodeAssignment
	if aliasID {
		all = append(all, nodeAssignment{"id", "row." + identityKeys[0]})
	}
	for _, binding := range properties {
		all = append(all, nodeAssignment{binding.prop, "row." + binding.prop})
	}
	scopeRHS := "row." + PropScopeID
	if preserveExistingScopeID {
		scopeRHS = "CASE WHEN coalesce(row.scope_id, '') = '' THEN n.scope_id ELSE row.scope_id END"
	}
	all = append(all, nodeAssignment{PropScopeID, scopeRHS})
	for _, prop := range []string{PropGenerationID, PropEvidenceSource, PropTruthLevel, PropSourceFactID, PropRulePack, PropRulePackVersion} {
		all = append(all, nodeAssignment{prop, "row." + prop})
	}

	predicate := ownedNodePredicate
	if adoptLegacyUnpackedOwner {
		if adoptUnownedStubOwner {
			predicate = ownedNodeAdoptUnownedStubPredicate
		} else {
			predicate = ownedNodeAdoptLegacyPredicate
		}
	}

	writeSet := func(clause string, items []nodeAssignment, guarded bool) {
		b.WriteString(clause)
		for i, a := range items {
			if i > 0 {
				b.WriteString(",\n    ")
			}
			b.WriteString("n." + a.lhs + " = ")
			if guarded {
				b.WriteString("CASE WHEN " + predicate + " THEN " + a.rhs + " ELSE n." + a.lhs + " END")
			} else {
				b.WriteString(a.rhs)
			}
		}
	}
	if !preserveForeignOwner {
		writeSet("\nSET ", all, false)
		return b.String()
	}
	writeSet("\nON CREATE SET ", all, false)
	matched := slices.DeleteFunc(slices.Clone(all), func(a nodeAssignment) bool {
		return a.lhs == PropEvidenceSource || a.lhs == PropRulePack
	})
	if adoptLegacyUnpackedOwner {
		// Append ownership upgrade assignment(s) LAST so every preceding
		// property assignment reads the pre-update values before stamping
		// ownership for RETURN evaluation. When AdoptUnownedStubOwner is false,
		// n.evidence_source already equals row.evidence_source and is never
		// reassigned. When AdoptUnownedStubOwner is true, sequential Cypher
		// SET updates n.evidence_source before n.rule_pack, which still
		// satisfies the (n.evidence_source = row.evidence_source AND
		// n.rule_pack IS NULL) branch for unowned stubs while leaving foreign
		// writers false.
		if adoptUnownedStubOwner {
			matched = append(matched, nodeAssignment{PropEvidenceSource, "row." + PropEvidenceSource})
		}
		matched = append(matched, nodeAssignment{PropRulePack, "row." + PropRulePack})
	}
	writeSet("\nON MATCH SET ", matched, true)
	return b.String()
}

// WriteNodes upserts nodes matching spec and stamps standardized provenance
// and truth_level onto every row. Nested maps (including attributes) are
// stripped safely and omitted optional properties receive explicit nil (or
// configured PropertyDefaults). Dispatches via GroupExecutor when available.
func (w *GenericNodeWriter) WriteNodes(
	ctx context.Context,
	spec NodeWriteSpec,
	rows []map[string]any,
	prov Provenance,
) error {
	if len(rows) == 0 {
		return nil
	}
	stmts, err := w.buildNodeUpsertStatements(spec, rows, prov, false)
	if err != nil {
		return err
	}
	return dispatchUpsert(ctx, w.executor, stmts)
}

// buildNodeUpsertStatements validates and shapes rows into batched upsert
// statements. With counted set, it uses the owned-row count variant of the
// plan and binds the owner parameters that variant reads.
func (w *GenericNodeWriter) buildNodeUpsertStatements(
	spec NodeWriteSpec,
	rows []map[string]any,
	prov Provenance,
	counted bool,
) ([]sourcecypher.Statement, error) {
	if w.executor == nil {
		return nil, fmt.Errorf("generic node writer executor is required")
	}
	np, err := validateProvenance(prov, false)
	if err != nil {
		return nil, fmt.Errorf("generic node writer: %w", err)
	}
	if err := requireAdoptRulePack(spec.AdoptLegacyUnpackedOwner, np.rulePack); err != nil {
		return nil, fmt.Errorf("generic node writer: %w", err)
	}
	plan, err := w.compileNodeWritePlan(spec)
	if err != nil {
		return nil, fmt.Errorf("generic node writer: %w", err)
	}

	shaped := make([]map[string]any, 0, len(rows))
	for rowIdx, row := range rows {
		out := make(map[string]any, plan.rowCapacity)
		for _, idKey := range plan.identityKeys {
			val, idErr := validateNonEmptyIdentityValue(row, idKey, rowIdx, "generic node", plan.label)
			if idErr != nil {
				return nil, idErr
			}
			out[idKey] = val
		}
		for _, binding := range plan.properties {
			if raw, present := row[binding.prop]; present {
				if sanitized, ok := sanitizeValue(raw); ok {
					out[binding.prop] = sanitized
					continue
				}
			}
			if binding.hasDefault {
				out[binding.prop] = binding.defVal
			} else {
				out[binding.prop] = nil
			}
		}
		stampProvenance(out, row, np, plan.preserveExistingScopeID)
		shaped = append(shaped, out)
	}

	cypher := plan.cypher
	if counted {
		cypher = plan.countedCypher
	}
	stmts := sourcecypher.BuildBatchedStatements(cypher, shaped, w.batchSize)
	for i := range stmts {
		batchRows := stmts[i].Parameters["rows"].([]map[string]any)
		stmts[i].Operation = sourcecypher.OperationCanonicalUpsert
		stmts[i].Parameters[sourcecypher.StatementMetadataPhaseKey] = plan.phase
		stmts[i].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = plan.label
		stmts[i].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
			"label=%s rows=%d",
			plan.label,
			len(batchRows),
		)
		if counted {
			stmts[i].Parameters["owner_evidence_source"] = np.evidenceSource
			stmts[i].Parameters["owner_rule_pack"] = np.rulePack
		}
	}
	return stmts, nil
}

// RetractNodes deletes nodes matching the given identity maps using batched
// UNWIND statements dispatched sequentially through Execute (never
// ExecuteGroup). When spec.ScopeIDs is non-empty, deletion is fenced with
// `n.scope_id IN $scope_ids` (and `n.evidence_source = $evidence_source` when
// spec.EvidenceSource is set) so foreign-scope nodes cannot be deleted.
func (w *GenericNodeWriter) RetractNodes(
	ctx context.Context,
	spec NodeRetractSpec,
	identities []map[string]any,
) error {
	if len(identities) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("generic node writer executor is required")
	}
	if err := ValidateIdentityKeys(spec.Label, spec.IdentityKeys); err != nil {
		return fmt.Errorf("generic node retract: %w", err)
	}

	rows := make([]map[string]any, 0, len(identities))
	for i, identity := range identities {
		out := make(map[string]any, len(spec.IdentityKeys))
		for _, idKey := range spec.IdentityKeys {
			val, err := validateNonEmptyIdentityValue(identity, idKey, i, "generic node retract", spec.Label)
			if err != nil {
				return err
			}
			out[idKey] = val
		}
		rows = append(rows, out)
	}

	evidenceSource := strings.TrimSpace(spec.EvidenceSource)
	rulePack := strings.TrimSpace(spec.RulePack)
	if err := requireAdoptRulePack(spec.AdoptLegacyUnpackedOwner, rulePack); err != nil {
		return err
	}
	cypher := buildNodeIdentityRetractCypher(spec.Label, spec.IdentityKeys, len(spec.ScopeIDs) > 0, evidenceSource != "", rulePack != "", spec.AdoptLegacyUnpackedOwner, spec.OrphanOnly)
	phase := strings.TrimSpace(spec.Phase)
	if phase == "" {
		phase = defaultNodeWritePhase
	}

	stmts := sourcecypher.BuildBatchedStatements(cypher, rows, w.batchSize)
	for i := range stmts {
		batchRows := stmts[i].Parameters["rows"].([]map[string]any)
		stmts[i].Operation = sourcecypher.OperationCanonicalRetract
		if len(spec.ScopeIDs) > 0 {
			stmts[i].Parameters["scope_ids"] = slices.Clone(spec.ScopeIDs)
		}
		if evidenceSource != "" {
			stmts[i].Parameters["evidence_source"] = evidenceSource
		}
		if rulePack != "" {
			stmts[i].Parameters["rule_pack"] = rulePack
		}
		stmts[i].Parameters[sourcecypher.StatementMetadataPhaseKey] = phase
		stmts[i].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = spec.Label
		stmts[i].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
			"label=%s retract rows=%d evidence_source=%s",
			spec.Label,
			len(batchRows),
			evidenceSource,
		)
	}

	return dispatchRetract(ctx, w.executor, stmts)
}

// RetractNodesByScope deletes all nodes of spec.Label owned by
// spec.EvidenceSource in spec.ScopeIDs (plus optional spec.RulePack), running
// sequentially through Execute (never ExecuteGroup). Both ScopeIDs and
// EvidenceSource are required so broad unscoped deletes fail closed.
func (w *GenericNodeWriter) RetractNodesByScope(ctx context.Context, spec NodeRetractSpec) error {
	if len(spec.ScopeIDs) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("generic node writer executor is required")
	}
	if err := ValidateLabel(spec.Label); err != nil {
		return fmt.Errorf("generic node scope retract: %w", err)
	}
	evidenceSource := strings.TrimSpace(spec.EvidenceSource)
	if evidenceSource == "" {
		return fmt.Errorf("generic node scope retract requires non-empty evidence_source")
	}
	rulePack := strings.TrimSpace(spec.RulePack)
	if err := requireAdoptRulePack(spec.AdoptLegacyUnpackedOwner, rulePack); err != nil {
		return err
	}
	phase := strings.TrimSpace(spec.Phase)
	if phase == "" {
		phase = defaultNodeWritePhase
	}

	var b strings.Builder
	b.WriteString("MATCH (n:")
	b.WriteString(spec.Label)
	b.WriteString(")\nWHERE n.scope_id IN $scope_ids\n  AND n.evidence_source = $evidence_source")
	if rulePack != "" {
		b.WriteString("\n  AND ")
		b.WriteString(rulePackRetractClause("n", spec.AdoptLegacyUnpackedOwner))
	}
	if spec.OrphanOnly {
		b.WriteString("\n  AND NOT EXISTS { (n)--() }\nDELETE n")
	} else {
		b.WriteString("\nDETACH DELETE n")
	}

	params := map[string]any{
		"scope_ids":                                  slices.Clone(spec.ScopeIDs),
		"evidence_source":                            evidenceSource,
		sourcecypher.StatementMetadataPhaseKey:       phase,
		sourcecypher.StatementMetadataEntityLabelKey: spec.Label,
		sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
			"label=%s retract scopes=%d generation=%s",
			spec.Label,
			len(spec.ScopeIDs),
			strings.TrimSpace(spec.GenerationID),
		),
	}
	if rulePack != "" {
		params["rule_pack"] = rulePack
	}

	stmt := sourcecypher.Statement{
		Operation:  sourcecypher.OperationCanonicalRetract,
		Cypher:     b.String(),
		Parameters: params,
	}
	return dispatchRetract(ctx, w.executor, []sourcecypher.Statement{stmt})
}

func buildNodeIdentityRetractCypher(
	label string,
	identityKeys []string,
	fenceScope bool,
	fenceEvidence bool,
	fenceRulePack bool,
	adoptLegacyUnpackedOwner bool,
	orphanOnly bool,
) string {
	var b strings.Builder
	b.WriteString("UNWIND $rows AS row\nMATCH (n:")
	b.WriteString(label)
	b.WriteString(" {")
	for i, key := range identityKeys {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(key)
		b.WriteString(": row.")
		b.WriteString(key)
	}
	b.WriteString("})")

	var predicates []string
	if fenceScope {
		predicates = append(predicates, "n.scope_id IN $scope_ids")
	}
	if fenceEvidence {
		predicates = append(predicates, "n.evidence_source = $evidence_source")
	}
	if fenceRulePack {
		predicates = append(predicates, rulePackRetractClause("n", adoptLegacyUnpackedOwner))
	}
	if orphanOnly {
		predicates = append(predicates, "NOT EXISTS { (n)--() }")
	}
	if len(predicates) > 0 {
		b.WriteString("\nWHERE ")
		b.WriteString(strings.Join(predicates, "\n  AND "))
	}
	if orphanOnly {
		b.WriteString("\nDELETE n")
	} else {
		b.WriteString("\nDETACH DELETE n")
	}
	return b.String()
}
