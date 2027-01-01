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
)

const defaultEdgeWritePhase = "generic_edge"

// EdgeWriteSpec declares the schema-validated edge upsert shape for
// GenericEdgeWriter.WriteEdges.
type EdgeWriteSpec struct {
	// SourceLabel and TargetLabel must satisfy graph.IsRegisteredLabel.
	SourceLabel string
	TargetLabel string
	// SourceIdentityKeys and TargetIdentityKeys must each match one complete
	// uniqueness, node-key, or uid-lookup (Rationale) key group from
	// graph.IdentityKeyGroupsForLabel for their respective labels.
	SourceIdentityKeys []string
	TargetIdentityKeys []string
	// SourceRowKeys and TargetRowKeys optionally override the row map field
	// names carrying source and target identity values. When omitted, defaults
	// to "source_<key>" and "target_<key>".
	SourceRowKeys []string
	TargetRowKeys []string
	// EdgeType must satisfy edgetype.IsRegistered.
	EdgeType string
	// RelationshipIdentityKeys optionally names relationship properties placed
	// inside the relationship MERGE pattern (`MERGE (source)-[rel:TYPE {k: row.k}]->(target)`)
	// so parallel relationships between the same endpoints stay distinct. Every
	// listed key must be a valid non-provenance property name and must be
	// present and non-empty on every row.
	RelationshipIdentityKeys []string
	// Properties lists mutable relationship property names to SET from each
	// row (excluding standardized provenance keys, which are stamped
	// automatically). Any property also listed in RelationshipIdentityKeys is
	// bound in the MERGE pattern rather than redundantly SET.
	Properties []string
	// PropertyDefaults optionally supplies typed zero values for omitted row
	// keys. Any declared property without a default receives explicit nil when
	// omitted from a row.
	PropertyDefaults map[string]any
	// PreserveForeignOwner makes the edge upsert touch only relationships this
	// writer owns. Newly created edges stamp all properties and provenance via
	// ON CREATE SET; matched edges update in ON MATCH SET only when their
	// evidence_source and rule_pack match the incoming write, so foreign-owned
	// and bare-NULL edges keep their properties and provenance untouched across
	// writes and retracts.
	PreserveForeignOwner bool
	// AdoptLegacyUnpackedOwner widens PreserveForeignOwner so a pre-migration
	// Tier-1 edge carrying the exact same evidence_source and a NULL rule_pack
	// is adopted on match (stamping rule_pack last in ON MATCH SET) instead of
	// being suppressed as foreign-owned. Fails closed if set without
	// PreserveForeignOwner.
	AdoptLegacyUnpackedOwner bool
	// PreserveForeignTargetOwner fences edge MERGE execution on target node
	// ownership (`target.evidence_source = $evidence_source AND
	// coalesce(target.rule_pack, '') = coalesce($rule_pack, '')`) via a Cypher
	// FOREACH guard after both endpoint MATCHes. When a target node is
	// foreign-owned or bare-NULL, no edge is created or modified on it, while
	// WriteEdgesCounted still counts matched endpoint pairs so callers only
	// defer when an endpoint node is actually missing.
	PreserveForeignTargetOwner bool
	// Phase optionally overrides StatementMetadataPhaseKey for diagnostics.
	Phase string
}

// EdgeRetractSpec declares the schema-validated scope-fenced edge retraction
// shape for GenericEdgeWriter.RetractEdges and RetractEdgesBySourceIDs.
type EdgeRetractSpec struct {
	// SourceLabel must satisfy graph.IsRegisteredLabel.
	SourceLabel string
	// TargetLabel must satisfy graph.IsRegisteredLabel for RetractEdges. For
	// RetractEdgesBySourceIDs it may be left empty to match any target label
	// while anchored on SourceLabel's identity index.
	TargetLabel string
	// EdgeTypes lists one or more registered edge types to retract. Every
	// entry must satisfy edgetype.IsRegistered.
	EdgeTypes []string
	// SourceIdentityKey names the source identity property anchored by
	// RetractEdgesBySourceIDs. Must match a standalone single-property
	// uniqueness or uid-lookup key group from
	// graph.IdentityKeyGroupsForLabel(SourceLabel).
	SourceIdentityKey string
	// ScopeIDs and EvidenceSource are required so edge retracts never delete
	// foreign-scope or foreign-writer edges.
	ScopeIDs       []string
	EvidenceSource string
	// RulePack optionally adds `AND rel.rule_pack = $rule_pack`.
	RulePack string
	// AdoptLegacyUnpackedOwner widens the RulePack retract predicate to
	// `coalesce(rel.rule_pack, $rule_pack) = $rule_pack` (still fenced by
	// `rel.evidence_source = $evidence_source`, never an OR) so pre-migration
	// Tier-1 edges lacking rule_pack are cleaned up instead of leaking across
	// upgrades. Requires a non-empty RulePack (fails closed with
	// ErrAdoptRequiresRulePack otherwise).
	AdoptLegacyUnpackedOwner bool
	// GenerationID is recorded in statement metadata diagnostics.
	GenerationID string
	// Phase optionally overrides StatementMetadataPhaseKey for diagnostics.
	Phase string
}

type edgePropertyBinding struct {
	prop       string
	hasDefault bool
	defVal     any
}

type compiledEdgeWritePlan struct {
	sourceLabel         string
	targetLabel         string
	edgeType            string
	phase               string
	batchProvCypher     string
	rowProvCypher       string
	sourceIdentityKeys  []string
	targetIdentityKeys  []string
	sourceRowKeys       []string
	targetRowKeys       []string
	relIdentityKeys     []string
	singleEndpointPair  bool
	sourceRowKey0       string
	targetRowKey0       string
	endpointKeyCount    int
	canSkipRowProvCheck bool
	properties          []edgePropertyBinding
	baseRowCapacity     int
	rowProvCapacity     int
}

// GenericEdgeWriter executes schema-validated batched MATCH-MATCH-MERGE edge
// upserts and scope-fenced DELETE edge retractions through the Executor seam.
type GenericEdgeWriter struct {
	executor  sourcecypher.Executor
	batchSize int
	planCache sync.Map // string -> *compiledEdgeWritePlan
}

// NewGenericEdgeWriter returns a GenericEdgeWriter backed by executor. A
// batchSize <= 0 defaults to storage/cypher.DefaultBatchSize (500).
func NewGenericEdgeWriter(executor sourcecypher.Executor, batchSize int) *GenericEdgeWriter {
	return &GenericEdgeWriter{
		executor:  executor,
		batchSize: resolveBatchSize(batchSize),
	}
}

func (w *GenericEdgeWriter) compileEdgeWritePlan(spec EdgeWriteSpec) (*compiledEdgeWritePlan, error) {
	cacheKey := ""
	if len(spec.PropertyDefaults) == 0 {
		cacheKey = edgeWritePlanCacheKey(spec)
		if cached, ok := w.planCache.Load(cacheKey); ok {
			return cached.(*compiledEdgeWritePlan), nil
		}
	}

	if spec.AdoptLegacyUnpackedOwner && !spec.PreserveForeignOwner {
		return nil, fmt.Errorf("AdoptLegacyUnpackedOwner requires PreserveForeignOwner for edge type %q", spec.EdgeType)
	}
	if err := ValidateIdentityKeys(spec.SourceLabel, spec.SourceIdentityKeys); err != nil {
		return nil, fmt.Errorf("source endpoint: %w", err)
	}
	if err := ValidateIdentityKeys(spec.TargetLabel, spec.TargetIdentityKeys); err != nil {
		return nil, fmt.Errorf("target endpoint: %w", err)
	}
	if err := ValidateEdgeType(spec.EdgeType); err != nil {
		return nil, err
	}

	sourceRowKeys, err := resolveEndpointRowKeys("source", spec.SourceIdentityKeys, spec.SourceRowKeys)
	if err != nil {
		return nil, err
	}
	targetRowKeys, err := resolveEndpointRowKeys("target", spec.TargetIdentityKeys, spec.TargetRowKeys)
	if err != nil {
		return nil, err
	}

	relIDKeys, seenRelIDKeys, err := validateRelationshipIdentityKeys(spec.RelationshipIdentityKeys, spec.EdgeType)
	if err != nil {
		return nil, err
	}

	seenProps := make(map[string]struct{}, len(spec.Properties))
	bindings := make([]edgePropertyBinding, 0, len(spec.Properties))
	for _, prop := range spec.Properties {
		if err := ValidatePropertyName(prop); err != nil {
			return nil, err
		}
		if isProvenanceProperty(prop) {
			return nil, fmt.Errorf("edge property %q is a standardized provenance key stamped automatically", prop)
		}
		if _, dup := seenProps[prop]; dup {
			return nil, fmt.Errorf("duplicate edge property %q for edge type %q", prop, spec.EdgeType)
		}
		seenProps[prop] = struct{}{}
		if _, isRelKey := seenRelIDKeys[prop]; isRelKey {
			continue
		}
		defVal, hasDef := spec.PropertyDefaults[prop]
		if hasDef && isNestedMapValue(defVal) {
			return nil, fmt.Errorf("default value for edge property %q must not be a nested map", prop)
		}
		bindings = append(bindings, edgePropertyBinding{
			prop:       prop,
			hasDefault: hasDef,
			defVal:     defVal,
		})
	}
	for defKey := range spec.PropertyDefaults {
		if _, ok := seenProps[defKey]; !ok {
			return nil, fmt.Errorf("property default %q is not declared in edge spec properties", defKey)
		}
	}

	phase := strings.TrimSpace(spec.Phase)
	if phase == "" {
		phase = defaultEdgeWritePhase
	}

	batchProvCypher := buildEdgeUpsertCypher(
		spec.SourceLabel, spec.SourceIdentityKeys, sourceRowKeys,
		spec.TargetLabel, spec.TargetIdentityKeys, targetRowKeys,
		spec.EdgeType, relIDKeys, bindings, false,
		spec.PreserveForeignOwner, spec.AdoptLegacyUnpackedOwner, spec.PreserveForeignTargetOwner,
	)
	rowProvCypher := buildEdgeUpsertCypher(
		spec.SourceLabel, spec.SourceIdentityKeys, sourceRowKeys,
		spec.TargetLabel, spec.TargetIdentityKeys, targetRowKeys,
		spec.EdgeType, relIDKeys, bindings, true,
		spec.PreserveForeignOwner, spec.AdoptLegacyUnpackedOwner, spec.PreserveForeignTargetOwner,
	)

	canSkipRowProvCheck := edgeInputKeysDisjointFromRowProv(sourceRowKeys, targetRowKeys, relIDKeys, bindings)

	baseCap := len(sourceRowKeys) + len(targetRowKeys) + len(relIDKeys) + len(bindings)
	singlePair := len(sourceRowKeys) == 1 && len(targetRowKeys) == 1
	var srcKey0, tgtKey0 string
	if singlePair {
		srcKey0 = sourceRowKeys[0]
		tgtKey0 = targetRowKeys[0]
	}

	plan := &compiledEdgeWritePlan{
		sourceLabel:         spec.SourceLabel,
		targetLabel:         spec.TargetLabel,
		edgeType:            spec.EdgeType,
		phase:               phase,
		batchProvCypher:     batchProvCypher,
		rowProvCypher:       rowProvCypher,
		sourceIdentityKeys:  slices.Clone(spec.SourceIdentityKeys),
		targetIdentityKeys:  slices.Clone(spec.TargetIdentityKeys),
		sourceRowKeys:       sourceRowKeys,
		targetRowKeys:       targetRowKeys,
		relIdentityKeys:     relIDKeys,
		singleEndpointPair:  singlePair,
		sourceRowKey0:       srcKey0,
		targetRowKey0:       tgtKey0,
		endpointKeyCount:    len(sourceRowKeys) + len(targetRowKeys) + len(relIDKeys),
		canSkipRowProvCheck: canSkipRowProvCheck,
		properties:          bindings,
		baseRowCapacity:     baseCap,
		rowProvCapacity:     baseCap + 4,
	}
	if cacheKey != "" {
		w.planCache.Store(cacheKey, plan)
	}
	return plan, nil
}

// edgeInputKeysDisjointFromRowProv reports whether every source, target,
// relationship-identity, and declared property row key is pairwise distinct
// and disjoint from optional per-row provenance keys. When true,
// len(row) == endpointKeyCount + presentProps proves the row carries no
// optional provenance override keys.
func edgeInputKeysDisjointFromRowProv(sourceRowKeys, targetRowKeys, relIDKeys []string, bindings []edgePropertyBinding) bool {
	seen := make(map[string]struct{}, len(sourceRowKeys)+len(targetRowKeys)+len(relIDKeys)+len(bindings))
	for _, rk := range sourceRowKeys {
		if isOptionalRowProvenanceProperty(rk) {
			return false
		}
		if _, dup := seen[rk]; dup {
			return false
		}
		seen[rk] = struct{}{}
	}
	for _, rk := range targetRowKeys {
		if isOptionalRowProvenanceProperty(rk) {
			return false
		}
		if _, dup := seen[rk]; dup {
			return false
		}
		seen[rk] = struct{}{}
	}
	for _, rk := range relIDKeys {
		if _, dup := seen[rk]; dup {
			return false
		}
		seen[rk] = struct{}{}
	}
	for _, binding := range bindings {
		if _, dup := seen[binding.prop]; dup {
			return false
		}
		seen[binding.prop] = struct{}{}
	}
	return true
}

func resolveEndpointRowKeys(prefix string, identityKeys []string, override []string) ([]string, error) {
	if len(override) == 0 {
		out := make([]string, len(identityKeys))
		for i, key := range identityKeys {
			out[i] = prefix + "_" + key
		}
		return out, nil
	}
	if len(override) != len(identityKeys) {
		return nil, fmt.Errorf("%s row keys length (%d) must match identity keys length (%d)", prefix, len(override), len(identityKeys))
	}
	out := make([]string, len(override))
	for i, rk := range override {
		if !isStaticIdentifier(rk) {
			return nil, fmt.Errorf("%s row key %q is not a valid static identifier", prefix, rk)
		}
		out[i] = rk
	}
	return out, nil
}

func edgeWritePlanCacheKey(spec EdgeWriteSpec) string {
	var b strings.Builder
	b.Grow(len(spec.SourceLabel) + len(spec.TargetLabel) + len(spec.EdgeType) + len(spec.Phase) + 32)
	b.WriteString(spec.SourceLabel)
	b.WriteByte('|')
	b.WriteString(strings.Join(spec.SourceIdentityKeys, ","))
	b.WriteByte('|')
	b.WriteString(strings.Join(spec.SourceRowKeys, ","))
	b.WriteByte('|')
	b.WriteString(spec.TargetLabel)
	b.WriteByte('|')
	b.WriteString(strings.Join(spec.TargetIdentityKeys, ","))
	b.WriteByte('|')
	b.WriteString(strings.Join(spec.TargetRowKeys, ","))
	b.WriteByte('|')
	b.WriteString(spec.EdgeType)
	b.WriteByte('|')
	b.WriteString(strings.Join(spec.RelationshipIdentityKeys, ","))
	b.WriteByte('|')
	b.WriteString(strings.Join(spec.Properties, ","))
	b.WriteByte('|')
	b.WriteString(spec.Phase)
	if spec.PreserveForeignOwner {
		b.WriteString("|own")
		if spec.AdoptLegacyUnpackedOwner {
			b.WriteString("|adopt")
		}
	}
	if spec.PreserveForeignTargetOwner {
		b.WriteString("|tgtown")
	}
	return b.String()
}

type edgeAssignment struct{ lhs, rhs string }

func ownedEdgePredicate(rulePackRHS string, adoptLegacy bool) string {
	if adoptLegacy {
		return "(rel.evidence_source = $evidence_source AND (coalesce(rel.rule_pack, '') = coalesce(" + rulePackRHS + ", '') OR (rel.rule_pack IS NULL AND coalesce(" + rulePackRHS + ", '') <> '')))"
	}
	return "rel.evidence_source = $evidence_source AND coalesce(rel.rule_pack, '') = coalesce(" + rulePackRHS + ", '')"
}

func ownedTargetNodePredicate(rulePackRHS string) string {
	return "target.evidence_source = $evidence_source AND coalesce(target.rule_pack, '') = coalesce(" + rulePackRHS + ", '')"
}

func buildEdgeUpsertCypher(
	sourceLabel string, sourceIDKeys, sourceRowKeys []string,
	targetLabel string, targetIDKeys, targetRowKeys []string,
	edgeType string,
	relIDKeys []string,
	properties []edgePropertyBinding,
	perRowOptionalProvenance bool,
	preserveForeignOwner bool,
	adoptLegacyUnpackedOwner bool,
	preserveForeignTargetOwner bool,
) string {
	var b strings.Builder
	b.Grow(320 + len(properties)*32 + len(relIDKeys)*24)
	b.WriteString("UNWIND $rows AS row\nMATCH (source:")
	b.WriteString(sourceLabel)
	b.WriteString(" {")
	for i, key := range sourceIDKeys {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(key)
		b.WriteString(": row.")
		b.WriteString(sourceRowKeys[i])
	}
	b.WriteString("})\nMATCH (target:")
	b.WriteString(targetLabel)
	b.WriteString(" {")
	for i, key := range targetIDKeys {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(key)
		b.WriteString(": row.")
		b.WriteString(targetRowKeys[i])
	}
	b.WriteString("})")

	rulePackRHS := "$" + PropRulePack
	if perRowOptionalProvenance {
		rulePackRHS = "row." + PropRulePack
	}

	indent := ""
	if preserveForeignTargetOwner {
		b.WriteString("\nFOREACH (_ IN CASE WHEN ")
		b.WriteString(ownedTargetNodePredicate(rulePackRHS))
		b.WriteString(" THEN [1] ELSE [] END |")
		indent = "    "
	}

	b.WriteString("\n")
	b.WriteString(indent)
	b.WriteString("MERGE (source)-[rel:")
	b.WriteString(edgeType)
	if len(relIDKeys) > 0 {
		b.WriteString(" {")
		for i, key := range relIDKeys {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(key)
			b.WriteString(": row.")
			b.WriteString(key)
		}
		b.WriteByte('}')
	}
	b.WriteString("]->(target)")

	all := make([]edgeAssignment, 0, len(properties)+len(provenanceProperties))
	for _, binding := range properties {
		all = append(all, edgeAssignment{binding.prop, "row." + binding.prop})
	}
	for _, provProp := range provenanceProperties {
		if perRowOptionalProvenance && isOptionalRowProvenanceProperty(provProp) {
			all = append(all, edgeAssignment{provProp, "row." + provProp})
		} else {
			all = append(all, edgeAssignment{provProp, "$" + provProp})
		}
	}

	predicate := ownedEdgePredicate(rulePackRHS, adoptLegacyUnpackedOwner)
	writeSet := func(clause string, items []edgeAssignment, guarded bool) {
		b.WriteString("\n")
		b.WriteString(indent)
		b.WriteString(clause)
		for i, a := range items {
			if i > 0 {
				b.WriteString(",\n")
				b.WriteString(indent)
				b.WriteString("    ")
			}
			b.WriteString("rel." + a.lhs + " = ")
			if guarded {
				b.WriteString("CASE WHEN " + predicate + " THEN " + a.rhs + " ELSE rel." + a.lhs + " END")
			} else {
				b.WriteString(a.rhs)
			}
		}
	}

	if !preserveForeignOwner {
		writeSet("SET ", all, false)
	} else {
		writeSet("ON CREATE SET ", all, false)
		matched := slices.DeleteFunc(slices.Clone(all), func(a edgeAssignment) bool {
			return a.lhs == PropEvidenceSource || a.lhs == PropRulePack
		})
		if adoptLegacyUnpackedOwner {
			// Append rel.rule_pack LAST so every preceding property assignment
			// observes the pre-update value before stamping ownership on match.
			matched = append(matched, edgeAssignment{PropRulePack, rulePackRHS})
		}
		writeSet("ON MATCH SET ", matched, true)
	}

	if preserveForeignTargetOwner {
		b.WriteString("\n)")
	}
	return b.String()
}

func rowHasOptionalEdgeProvenanceOverride(row map[string]any, np normalizedProvenance) bool {
	if np.generationID == "" {
		if _, override := resolveRowOptionalStringOverride(row, PropGenerationID, ""); override {
			return true
		}
	}
	if _, override := resolveRowOptionalStringOverride(row, PropSourceFactID, np.sourceFactID); override {
		return true
	}
	if _, override := resolveRowOptionalStringOverride(row, PropRulePack, np.rulePack); override {
		return true
	}
	if _, override := resolveRowOptionalStringOverride(row, PropRulePackVersion, np.rulePackVersion); override {
		return true
	}
	return false
}

// WriteEdges upserts edges matching spec using MATCH-MATCH-MERGE so missing
// endpoints never fabricate nodes. Standardized provenance and truth_level are
// stamped onto every edge (via statement-level parameters when constant across
// the batch, promoting to per-row optional provenance fields automatically if
// any row overrides generation_id, source_fact_id, rule_pack, or
// rule_pack_version). Dispatches via GroupExecutor when supported.
func (w *GenericEdgeWriter) WriteEdges(
	ctx context.Context,
	spec EdgeWriteSpec,
	rows []map[string]any,
	prov Provenance,
) error {
	stmts, err := w.buildEdgeUpsertStatements(spec, rows, prov)
	if err != nil {
		return err
	}
	return dispatchUpsert(ctx, w.executor, stmts)
}

func (w *GenericEdgeWriter) buildEdgeUpsertStatements(
	spec EdgeWriteSpec,
	rows []map[string]any,
	prov Provenance,
) ([]sourcecypher.Statement, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	if w.executor == nil {
		return nil, fmt.Errorf("generic edge writer executor is required")
	}
	np, err := validateProvenance(prov, true)
	if err != nil {
		return nil, fmt.Errorf("generic edge writer: %w", err)
	}
	if err := requireAdoptRulePack(spec.AdoptLegacyUnpackedOwner, np.rulePack); err != nil {
		return nil, fmt.Errorf("generic edge writer: %w", err)
	}
	plan, err := w.compileEdgeWritePlan(spec)
	if err != nil {
		return nil, fmt.Errorf("generic edge writer: %w", err)
	}

	shaped := make([]map[string]any, len(rows))
	useRowProv := false
	singlePair := plan.singleEndpointPair
	srcKey0 := plan.sourceRowKey0
	tgtKey0 := plan.targetRowKey0
	props := plan.properties
	endpointCount := plan.endpointKeyCount
	canSkipProv := plan.canSkipRowProvCheck

	for rowIdx, row := range rows {
		capHint := plan.baseRowCapacity
		if useRowProv {
			capHint = plan.rowProvCapacity
		}
		out := make(map[string]any, capHint)

		if singlePair {
			sVal, sOK := row[srcKey0]
			if code := classifyIdentityValue(sVal, sOK); code != identityValueOK {
				return nil, identityValueError(code, srcKey0, rowIdx, "generic edge source", plan.edgeType)
			}
			tVal, tOK := row[tgtKey0]
			if code := classifyIdentityValue(tVal, tOK); code != identityValueOK {
				return nil, identityValueError(code, tgtKey0, rowIdx, "generic edge target", plan.edgeType)
			}
			out[srcKey0] = sVal
			out[tgtKey0] = tVal
		} else {
			for _, rk := range plan.sourceRowKeys {
				val, idErr := validateNonEmptyIdentityValue(row, rk, rowIdx, "generic edge source", plan.edgeType)
				if idErr != nil {
					return nil, idErr
				}
				out[rk] = val
			}
			for _, rk := range plan.targetRowKeys {
				val, idErr := validateNonEmptyIdentityValue(row, rk, rowIdx, "generic edge target", plan.edgeType)
				if idErr != nil {
					return nil, idErr
				}
				out[rk] = val
			}
		}

		for _, rk := range plan.relIdentityKeys {
			val, idErr := validateNonEmptyIdentityValue(row, rk, rowIdx, "generic edge identity", plan.edgeType)
			if idErr != nil {
				return nil, idErr
			}
			out[rk] = val
		}

		presentProps := 0
		for i := range props {
			binding := &props[i]
			if raw, present := row[binding.prop]; present {
				presentProps++
				if !isNestedMapValue(raw) {
					out[binding.prop] = raw
					continue
				}
			}
			if binding.hasDefault {
				out[binding.prop] = binding.defVal
			} else {
				out[binding.prop] = nil
			}
		}

		if useRowProv {
			stampOptionalRowProvenance(out, row, np)
		} else if (!canSkipProv || len(row) > endpointCount+presentProps) && rowHasOptionalEdgeProvenanceOverride(row, np) {
			useRowProv = true
			for prev := 0; prev < rowIdx; prev++ {
				stampOptionalRowProvenanceDefaults(shaped[prev], np)
			}
			stampOptionalRowProvenance(out, row, np)
		}

		shaped[rowIdx] = out
	}

	cypher := plan.batchProvCypher
	paramCap := 11
	if useRowProv {
		cypher = plan.rowProvCypher
		paramCap = 7
	}

	batchSize := w.batchSize
	numBatches := (len(shaped) + batchSize - 1) / batchSize
	stmts := make([]sourcecypher.Statement, 0, numBatches)
	for start := 0; start < len(shaped); start += batchSize {
		end := start + batchSize
		if end > len(shaped) {
			end = len(shaped)
		}
		batchRows := shaped[start:end]
		params := make(map[string]any, paramCap)
		params["rows"] = batchRows
		params[PropScopeID] = np.scopeIDParam
		params[PropEvidenceSource] = np.evidenceSourceParam
		params[PropTruthLevel] = np.truthLevelParam
		if !useRowProv {
			params[PropGenerationID] = np.generationIDParam
			params[PropSourceFactID] = np.sourceFactIDParam
			params[PropRulePack] = np.rulePackParam
			params[PropRulePackVersion] = np.rulePackVersionParam
		}
		params[sourcecypher.StatementMetadataPhaseKey] = plan.phase
		params[sourcecypher.StatementMetadataEntityLabelKey] = plan.edgeType
		params[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
			"edge=%s rows=%d",
			plan.edgeType,
			len(batchRows),
		)
		stmts = append(stmts, sourcecypher.Statement{
			Operation:  sourcecypher.OperationCanonicalUpsert,
			Cypher:     cypher,
			Parameters: params,
		})
	}

	return stmts, nil
}

// EdgeUpsertCypher validates spec and returns the canonical batched Cypher
// upsert template GenericEdgeWriter executes for it.
func EdgeUpsertCypher(spec EdgeWriteSpec) (string, error) {
	w := &GenericEdgeWriter{}
	plan, err := w.compileEdgeWritePlan(spec)
	if err != nil {
		return "", err
	}
	return plan.batchProvCypher, nil
}
