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
	// Properties lists mutable relationship property names to SET from each
	// row (excluding standardized provenance keys, which are stamped
	// automatically).
	Properties []string
	// PropertyDefaults optionally supplies typed zero values for omitted row
	// keys. Any declared property without a default receives explicit nil when
	// omitted from a row.
	PropertyDefaults map[string]any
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
		spec.EdgeType, bindings, false,
	)
	rowProvCypher := buildEdgeUpsertCypher(
		spec.SourceLabel, spec.SourceIdentityKeys, sourceRowKeys,
		spec.TargetLabel, spec.TargetIdentityKeys, targetRowKeys,
		spec.EdgeType, bindings, true,
	)

	// canSkipRowProvCheck is true when every source, target, and declared
	// property row key is pairwise distinct and disjoint from optional per-row
	// provenance keys. In that case, len(row) == endpointKeyCount + presentProps
	// proves the row carries no optional provenance override keys.
	canSkipRowProvCheck := true
	seenInputKeys := make(map[string]struct{}, len(sourceRowKeys)+len(targetRowKeys)+len(bindings))
	for _, rk := range sourceRowKeys {
		if isOptionalRowProvenanceProperty(rk) {
			canSkipRowProvCheck = false
		}
		if _, dup := seenInputKeys[rk]; dup {
			canSkipRowProvCheck = false
		}
		seenInputKeys[rk] = struct{}{}
	}
	for _, rk := range targetRowKeys {
		if isOptionalRowProvenanceProperty(rk) {
			canSkipRowProvCheck = false
		}
		if _, dup := seenInputKeys[rk]; dup {
			canSkipRowProvCheck = false
		}
		seenInputKeys[rk] = struct{}{}
	}
	for _, binding := range bindings {
		if _, dup := seenInputKeys[binding.prop]; dup {
			canSkipRowProvCheck = false
		}
		seenInputKeys[binding.prop] = struct{}{}
	}

	baseCap := len(sourceRowKeys) + len(targetRowKeys) + len(bindings)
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
		singleEndpointPair:  singlePair,
		sourceRowKey0:       srcKey0,
		targetRowKey0:       tgtKey0,
		endpointKeyCount:    len(sourceRowKeys) + len(targetRowKeys),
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
	b.WriteString(strings.Join(spec.Properties, ","))
	b.WriteByte('|')
	b.WriteString(spec.Phase)
	return b.String()
}

func buildEdgeUpsertCypher(
	sourceLabel string, sourceIDKeys, sourceRowKeys []string,
	targetLabel string, targetIDKeys, targetRowKeys []string,
	edgeType string,
	properties []edgePropertyBinding,
	perRowOptionalProvenance bool,
) string {
	var b strings.Builder
	b.Grow(320 + len(properties)*32)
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
	b.WriteString("})\nMERGE (source)-[rel:")
	b.WriteString(edgeType)
	b.WriteString("]->(target)\nSET ")

	firstSet := true
	writeSet := func(prop string, rhsPrefix string) {
		if !firstSet {
			b.WriteString(",\n    ")
		}
		firstSet = false
		b.WriteString("rel.")
		b.WriteString(prop)
		b.WriteString(" = ")
		b.WriteString(rhsPrefix)
		b.WriteString(prop)
	}

	for _, binding := range properties {
		writeSet(binding.prop, "row.")
	}
	for _, provProp := range provenanceProperties {
		if perRowOptionalProvenance && isOptionalRowProvenanceProperty(provProp) {
			writeSet(provProp, "row.")
		} else {
			writeSet(provProp, "$")
		}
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
	if len(rows) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("generic edge writer executor is required")
	}
	np, err := validateProvenance(prov, true)
	if err != nil {
		return fmt.Errorf("generic edge writer: %w", err)
	}
	plan, err := w.compileEdgeWritePlan(spec)
	if err != nil {
		return fmt.Errorf("generic edge writer: %w", err)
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
				return identityValueError(code, srcKey0, rowIdx, "generic edge source", plan.edgeType)
			}
			tVal, tOK := row[tgtKey0]
			if code := classifyIdentityValue(tVal, tOK); code != identityValueOK {
				return identityValueError(code, tgtKey0, rowIdx, "generic edge target", plan.edgeType)
			}
			out[srcKey0] = sVal
			out[tgtKey0] = tVal
		} else {
			for _, rk := range plan.sourceRowKeys {
				val, idErr := validateNonEmptyIdentityValue(row, rk, rowIdx, "generic edge source", plan.edgeType)
				if idErr != nil {
					return idErr
				}
				out[rk] = val
			}
			for _, rk := range plan.targetRowKeys {
				val, idErr := validateNonEmptyIdentityValue(row, rk, rowIdx, "generic edge target", plan.edgeType)
				if idErr != nil {
					return idErr
				}
				out[rk] = val
			}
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

	return dispatchUpsert(ctx, w.executor, stmts)
}

func validateEdgeRetractTypes(edgeTypes []string) ([]string, error) {
	if len(edgeTypes) == 0 {
		return nil, fmt.Errorf("edge retract requires at least one registered edge type")
	}
	seen := make(map[string]struct{}, len(edgeTypes))
	out := make([]string, 0, len(edgeTypes))
	for _, et := range edgeTypes {
		if err := ValidateEdgeType(et); err != nil {
			return nil, err
		}
		if _, dup := seen[et]; dup {
			continue
		}
		seen[et] = struct{}{}
		out = append(out, et)
	}
	return out, nil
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

// EdgeRetractCypher validates spec and returns the canonical scope-fenced
// Cypher edge retract template GenericEdgeWriter.RetractEdges executes for it.
func EdgeRetractCypher(spec EdgeRetractSpec) (string, error) {
	if err := ValidateLabel(spec.SourceLabel); err != nil {
		return "", fmt.Errorf("generic edge retract source: %w", err)
	}
	if err := ValidateLabel(spec.TargetLabel); err != nil {
		return "", fmt.Errorf("generic edge retract target: %w", err)
	}
	edgeTypes, err := validateEdgeRetractTypes(spec.EdgeTypes)
	if err != nil {
		return "", fmt.Errorf("generic edge retract: %w", err)
	}
	return buildEdgeRetractCypher(spec.SourceLabel, spec.TargetLabel, edgeTypes, strings.TrimSpace(spec.RulePack)), nil
}

func buildEdgeRetractCypher(sourceLabel, targetLabel string, edgeTypes []string, rulePack string) string {
	var b strings.Builder
	b.WriteString("MATCH (source:")
	b.WriteString(sourceLabel)
	b.WriteString(")-[rel:")
	b.WriteString(strings.Join(edgeTypes, "|"))
	b.WriteString("]->(:")
	b.WriteString(targetLabel)
	b.WriteString(")\nWHERE rel.scope_id IN $scope_ids\n  AND rel.evidence_source = $evidence_source")
	if rulePack != "" {
		b.WriteString("\n  AND ")
		b.WriteString(rulePackAdoptPredicate("rel.rule_pack"))
	}
	b.WriteString("\nDELETE rel")
	return b.String()
}

// RetractEdges removes edges of spec.EdgeTypes between spec.SourceLabel and
// spec.TargetLabel fenced by rel.scope_id IN $scope_ids and
// rel.evidence_source = $evidence_source (plus optional rel.rule_pack). It
// deletes relationships only, never endpoint nodes, and always dispatches
// sequentially via Execute.
func (w *GenericEdgeWriter) RetractEdges(ctx context.Context, spec EdgeRetractSpec) error {
	if len(spec.ScopeIDs) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("generic edge writer executor is required")
	}
	if err := ValidateLabel(spec.SourceLabel); err != nil {
		return fmt.Errorf("generic edge retract source: %w", err)
	}
	if err := ValidateLabel(spec.TargetLabel); err != nil {
		return fmt.Errorf("generic edge retract target: %w", err)
	}
	edgeTypes, err := validateEdgeRetractTypes(spec.EdgeTypes)
	if err != nil {
		return fmt.Errorf("generic edge retract: %w", err)
	}
	evidenceSource := strings.TrimSpace(spec.EvidenceSource)
	if evidenceSource == "" {
		return fmt.Errorf("generic edge retract requires non-empty evidence_source")
	}
	rulePack := strings.TrimSpace(spec.RulePack)
	phase := strings.TrimSpace(spec.Phase)
	if phase == "" {
		phase = defaultEdgeWritePhase
	}

	cypher := buildEdgeRetractCypher(spec.SourceLabel, spec.TargetLabel, edgeTypes, rulePack)

	params := map[string]any{
		"scope_ids":                                  slices.Clone(spec.ScopeIDs),
		"evidence_source":                            evidenceSource,
		sourcecypher.StatementMetadataPhaseKey:       phase,
		sourcecypher.StatementMetadataEntityLabelKey: strings.Join(edgeTypes, "|"),
		sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
			"edge=%s retract scopes=%d generation=%s",
			strings.Join(edgeTypes, "|"),
			len(spec.ScopeIDs),
			strings.TrimSpace(spec.GenerationID),
		),
	}
	if rulePack != "" {
		params["rule_pack"] = rulePack
	}

	stmt := sourcecypher.Statement{
		Operation:  sourcecypher.OperationCanonicalRetract,
		Cypher:     cypher,
		Parameters: params,
	}
	return dispatchRetract(ctx, w.executor, []sourcecypher.Statement{stmt})
}

// RetractEdgesBySourceIDs removes scope- and writer-owned edges anchored on
// indexed source node identities (`WHERE source.<key> IN $source_ids`),
// avoiding full-label scans on large graphs. Always dispatches sequentially
// via Execute, never ExecuteGroup.
func (w *GenericEdgeWriter) RetractEdgesBySourceIDs(
	ctx context.Context,
	spec EdgeRetractSpec,
	sourceIDs []string,
) error {
	if len(sourceIDs) == 0 || len(spec.ScopeIDs) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("generic edge writer executor is required")
	}
	if err := ValidateIdentityKeys(spec.SourceLabel, []string{spec.SourceIdentityKey}); err != nil {
		return fmt.Errorf("generic edge retract by source ids: %w", err)
	}
	if spec.TargetLabel != "" {
		if err := ValidateLabel(spec.TargetLabel); err != nil {
			return fmt.Errorf("generic edge retract by source ids target: %w", err)
		}
	}
	edgeTypes, err := validateEdgeRetractTypes(spec.EdgeTypes)
	if err != nil {
		return fmt.Errorf("generic edge retract by source ids: %w", err)
	}
	evidenceSource := strings.TrimSpace(spec.EvidenceSource)
	if evidenceSource == "" {
		return fmt.Errorf("generic edge retract by source ids requires non-empty evidence_source")
	}
	rulePack := strings.TrimSpace(spec.RulePack)
	phase := strings.TrimSpace(spec.Phase)
	if phase == "" {
		phase = defaultEdgeWritePhase
	}

	var b strings.Builder
	b.WriteString("MATCH (source:")
	b.WriteString(spec.SourceLabel)
	b.WriteString(")-[rel:")
	b.WriteString(strings.Join(edgeTypes, "|"))
	b.WriteString("]->(")
	if spec.TargetLabel != "" {
		b.WriteString(":")
		b.WriteString(spec.TargetLabel)
	}
	b.WriteString(")\nWHERE source.")
	b.WriteString(spec.SourceIdentityKey)
	b.WriteString(" IN $source_ids\n  AND rel.scope_id IN $scope_ids\n  AND rel.evidence_source = $evidence_source")
	if rulePack != "" {
		b.WriteString("\n  AND ")
		b.WriteString(rulePackAdoptPredicate("rel.rule_pack"))
	}
	b.WriteString("\nDELETE rel")
	cypher := b.String()

	typeTag := strings.Join(edgeTypes, "|")
	batches := sourcecypher.ChunkStrings(sourceIDs, w.batchSize)
	stmts := make([]sourcecypher.Statement, 0, len(batches))
	for _, batch := range batches {
		params := map[string]any{
			"source_ids":                           batch,
			"scope_ids":                            slices.Clone(spec.ScopeIDs),
			"evidence_source":                      evidenceSource,
			sourcecypher.StatementMetadataPhaseKey: phase,
			sourcecypher.StatementMetadataEntityLabelKey: typeTag,
			sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
				"edge=%s retract_by_ids scopes=%d ids=%d",
				typeTag,
				len(spec.ScopeIDs),
				len(batch),
			),
		}
		if rulePack != "" {
			params["rule_pack"] = rulePack
		}
		stmts = append(stmts, sourcecypher.Statement{
			Operation:  sourcecypher.OperationCanonicalRetract,
			Cypher:     cypher,
			Parameters: params,
		})
	}
	return dispatchRetract(ctx, w.executor, stmts)
}
