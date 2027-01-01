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

const defaultNodePropertyPhase = "generic_node_property"

// NodePropertyWriteSpec declares the schema-validated property-update shape
// for GenericNodePropertyWriter.WriteNodeProperties.
//
// GenericNodePropertyWriter mutates rule-pack-owned properties on EXISTING
// nodes without fabricating missing nodes. ProvenancePrefix namespaces the
// seven standardized provenance properties (for example
// "ec2_block_device_kms_" -> "ec2_block_device_kms_scope_id", etc.) so a rule
// pack can retract its own properties without clobbering or clearing the
// underlying node's primary ownership metadata.
type NodePropertyWriteSpec struct {
	// Label is the target Neo4j node label. Must satisfy graph.IsRegisteredLabel.
	Label string
	// IdentityKeys are the MATCH/lookup identity properties (for example
	// ["uid"]). They must match one complete uniqueness, node-key, or
	// uid-lookup (Rationale) key group from
	// graph.IdentityKeyGroupsForLabel(Label).
	IdentityKeys []string
	// Properties lists the Neo4j node property names owned by this writer.
	// Every name must pass ValidatePropertyName.
	Properties []string
	// PropertyRowKeys optionally maps a Neo4j property name (from Properties)
	// to the source row key name (for example "ec2_block_device_kms_state" ->
	// "state"). Unmapped properties read row.<prop>.
	PropertyRowKeys map[string]string
	// PropertyDefaults optionally supplies typed zero values for omitted row
	// keys. Any declared property without a default receives explicit nil.
	PropertyDefaults map[string]any
	// ProvenancePrefix is required (non-empty) and prefixes the seven
	// standardized provenance property names on the node (for example
	// "ec2_block_device_kms_") so property writes and retracts never clobber
	// or erase the underlying node's primary provenance.
	ProvenancePrefix string
	// Phase optionally overrides StatementMetadataPhaseKey for diagnostics.
	Phase string
}

// NodePropertyRetractSpec declares the scope-fenced property retraction shape
// for GenericNodePropertyWriter.RetractNodeProperties and
// RetractNodePropertiesByIDs.
type NodePropertyRetractSpec struct {
	// Label is the target Neo4j node label. Must satisfy graph.IsRegisteredLabel.
	Label string
	// IdentityKey is used by RetractNodePropertiesByIDs to anchor on an
	// indexed node identity (`WHERE n.<IdentityKey> IN $node_ids`).
	IdentityKey string
	// Properties lists the rule-pack-owned node properties to REMOVE (in
	// addition to the seven standardized provenance properties, which are
	// always removed).
	Properties []string
	// ProvenancePrefix is required (non-empty) and must match the prefix used
	// by WriteNodeProperties so REMOVE never erases the underlying node's
	// primary provenance.
	ProvenancePrefix string
	// ScopeIDs and EvidenceSource are required so property retracts never clear
	// properties owned by another scope or writer.
	ScopeIDs       []string
	EvidenceSource string
	// RulePack optionally adds `AND n.<prefix>rule_pack = $rule_pack`.
	RulePack string
	// AdoptLegacyUnpackedOwner widens the RulePack fence to
	// `coalesce(n.<prefix>rule_pack, $rule_pack) = $rule_pack` (still fenced by
	// the prefixed evidence_source) so a retired same-evidence_source writer's
	// legacy properties, which carry no rule_pack, are cleaned up. Only a
	// trusted embedded pack that is that writer's declared successor may set it;
	// it fails closed with a blank RulePack.
	AdoptLegacyUnpackedOwner bool
	// GenerationID is recorded in statement metadata diagnostics.
	GenerationID string
	// Phase optionally overrides StatementMetadataPhaseKey for diagnostics.
	Phase string
}

type propertyFieldBinding struct {
	nodeProp   string
	rowKey     string
	hasDefault bool
	defVal     any
}

type compiledNodePropertyPlan struct {
	label            string
	phase            string
	cypher           string
	existenceCypher  string
	identityKeys     []string
	properties       []propertyFieldBinding
	provenancePrefix string
	useExistenceGate bool
	rowCapacity      int
}

// GenericNodePropertyWriter updates and retracts rule-pack-owned properties on
// already-materialized nodes without creating or deleting nodes.
type GenericNodePropertyWriter struct {
	executor  sourcecypher.Executor
	reader    sourcecypher.PostureExistenceReader
	batchSize int
	searchKey search.Dialect
	planCache sync.Map // string -> *compiledNodePropertyPlan
}

// NewGenericNodePropertyWriter returns a GenericNodePropertyWriter backed by
// executor using the default Neo4j infra search key dialect (search.On).
func NewGenericNodePropertyWriter(executor sourcecypher.Executor, batchSize int) *GenericNodePropertyWriter {
	return newGenericNodePropertyWriter(executor, nil, batchSize, search.On)
}

// NewGenericNodePropertyWriterWithDialect returns a GenericNodePropertyWriter
// whose property writes follow searchKey when a searched infra field is set.
// It panics on an invalid dialect.
func NewGenericNodePropertyWriterWithDialect(executor sourcecypher.Executor, batchSize int, searchKey search.Dialect) *GenericNodePropertyWriter {
	search.MustDialect(searchKey, "NewGenericNodePropertyWriterWithDialect")
	return newGenericNodePropertyWriter(executor, nil, batchSize, searchKey)
}

// NewGenericNodePropertyWriterWithExistenceReader returns a
// GenericNodePropertyWriter that pre-filters candidate rows via reader before
// running MERGE-anchored property SET statements, matching the never-create
// contract of the posture node writers.
func NewGenericNodePropertyWriterWithExistenceReader(
	executor sourcecypher.Executor,
	reader sourcecypher.PostureExistenceReader,
	batchSize int,
	searchKey search.Dialect,
) *GenericNodePropertyWriter {
	search.MustDialect(searchKey, "NewGenericNodePropertyWriterWithExistenceReader")
	return newGenericNodePropertyWriter(executor, reader, batchSize, searchKey)
}

func newGenericNodePropertyWriter(
	executor sourcecypher.Executor,
	reader sourcecypher.PostureExistenceReader,
	batchSize int,
	searchKey search.Dialect,
) *GenericNodePropertyWriter {
	return &GenericNodePropertyWriter{
		executor:  executor,
		reader:    reader,
		batchSize: resolveBatchSize(batchSize),
		searchKey: searchKey,
	}
}

func (w *GenericNodePropertyWriter) compileNodePropertyPlan(spec NodePropertyWriteSpec) (*compiledNodePropertyPlan, error) {
	useExistence := w.reader != nil
	cacheKey := ""
	if len(spec.PropertyDefaults) == 0 && len(spec.PropertyRowKeys) == 0 {
		cacheKey = nodePropertyPlanCacheKey(spec, w.searchKey, useExistence)
		if cached, ok := w.planCache.Load(cacheKey); ok {
			return cached.(*compiledNodePropertyPlan), nil
		}
	}

	if err := ValidateIdentityKeys(spec.Label, spec.IdentityKeys); err != nil {
		return nil, err
	}
	if err := ValidateProvenancePrefix(spec.ProvenancePrefix); err != nil {
		return nil, err
	}
	if len(spec.Properties) == 0 {
		return nil, fmt.Errorf("node property writer requires at least one property for label %q", spec.Label)
	}
	if useExistence && len(spec.IdentityKeys) != 1 {
		return nil, fmt.Errorf("existence-gated property writer requires a single identity key for label %q, got %d", spec.Label, len(spec.IdentityKeys))
	}

	provSet := make(map[string]struct{}, len(provenanceProperties))
	for _, pp := range provenanceProperties {
		provSet[spec.ProvenancePrefix+pp] = struct{}{}
	}

	seenProps := make(map[string]struct{}, len(spec.Properties))
	bindings := make([]propertyFieldBinding, 0, len(spec.Properties))
	searchedFields := search.Fields()
	touchesSearchField := false

	for _, prop := range spec.Properties {
		if err := ValidatePropertyName(prop); err != nil {
			return nil, err
		}
		if slices.Contains(spec.IdentityKeys, prop) {
			return nil, fmt.Errorf("node property %q duplicates an identity key for label %q", prop, spec.Label)
		}
		if isProvenanceProperty(prop) {
			return nil, fmt.Errorf("node property %q collides with unprefixed primary node provenance", prop)
		}
		if _, isProv := provSet[prop]; isProv {
			return nil, fmt.Errorf("node property %q collides with standardized provenance property", prop)
		}
		if _, dup := seenProps[prop]; dup {
			return nil, fmt.Errorf("duplicate node property %q for label %q", prop, spec.Label)
		}
		seenProps[prop] = struct{}{}

		rowKey := prop
		if mapped, ok := spec.PropertyRowKeys[prop]; ok {
			if !isStaticIdentifier(mapped) {
				return nil, fmt.Errorf("property row key %q for %q is not a valid static identifier", mapped, prop)
			}
			rowKey = mapped
		}
		defVal, hasDef := spec.PropertyDefaults[prop]
		if hasDef && isNestedMapValue(defVal) {
			return nil, fmt.Errorf("default value for node property %q must not be a nested map", prop)
		}
		if slices.Contains(searchedFields, prop) {
			touchesSearchField = true
		}
		bindings = append(bindings, propertyFieldBinding{
			nodeProp:   prop,
			rowKey:     rowKey,
			hasDefault: hasDef,
			defVal:     defVal,
		})
	}
	for mappedProp := range spec.PropertyRowKeys {
		if _, ok := seenProps[mappedProp]; !ok {
			return nil, fmt.Errorf("property row key mapping %q is not declared in properties", mappedProp)
		}
	}
	for defKey := range spec.PropertyDefaults {
		if _, ok := seenProps[defKey]; !ok {
			return nil, fmt.Errorf("property default %q is not declared in properties", defKey)
		}
	}

	phase := strings.TrimSpace(spec.Phase)
	if phase == "" {
		phase = defaultNodePropertyPhase
	}

	anchorClause := "MATCH"
	existenceCypher := ""
	if useExistence {
		anchorClause = "MERGE"
		existenceCypher = buildExistenceReadCypher(spec.Label, spec.IdentityKeys[0])
	}

	baseCypher := buildNodePropertyUpsertCypher(anchorClause, spec.Label, spec.IdentityKeys, bindings, spec.ProvenancePrefix)
	finalCypher := baseCypher
	if touchesSearchField {
		finalCypher = search.Statement(w.searchKey, spec.Label, "n", baseCypher)
	}

	plan := &compiledNodePropertyPlan{
		label:            spec.Label,
		phase:            phase,
		cypher:           finalCypher,
		existenceCypher:  existenceCypher,
		identityKeys:     slices.Clone(spec.IdentityKeys),
		properties:       bindings,
		provenancePrefix: spec.ProvenancePrefix,
		useExistenceGate: useExistence,
		rowCapacity:      len(spec.IdentityKeys) + len(bindings) + len(provenanceProperties),
	}
	if cacheKey != "" {
		w.planCache.Store(cacheKey, plan)
	}
	return plan, nil
}

func nodePropertyPlanCacheKey(spec NodePropertyWriteSpec, dialect search.Dialect, useExistence bool) string {
	var b strings.Builder
	b.Grow(len(spec.Label) + len(spec.ProvenancePrefix) + len(spec.Phase) + 32)
	b.WriteString(spec.Label)
	b.WriteByte('|')
	b.WriteString(strings.Join(spec.IdentityKeys, ","))
	b.WriteByte('|')
	b.WriteString(strings.Join(spec.Properties, ","))
	b.WriteByte('|')
	b.WriteString(spec.ProvenancePrefix)
	b.WriteByte('|')
	b.WriteString(dialect.String())
	b.WriteByte('|')
	if useExistence {
		b.WriteByte('1')
	} else {
		b.WriteByte('0')
	}
	b.WriteByte('|')
	b.WriteString(spec.Phase)
	return b.String()
}

func buildExistenceReadCypher(label string, identityKey string) string {
	var b strings.Builder
	b.WriteString("UNWIND $candidate_ids AS candidate_id\nMATCH (n:")
	b.WriteString(label)
	b.WriteString(" {")
	b.WriteString(identityKey)
	b.WriteString(": candidate_id})\nRETURN n.")
	b.WriteString(identityKey)
	b.WriteString(" AS existing_id")
	return b.String()
}

func buildNodePropertyUpsertCypher(
	anchorClause string,
	label string,
	identityKeys []string,
	properties []propertyFieldBinding,
	provenancePrefix string,
) string {
	var b strings.Builder
	b.Grow(256 + len(properties)*40)
	b.WriteString("UNWIND $rows AS row\n")
	b.WriteString(anchorClause)
	b.WriteString(" (n:")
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
	b.WriteString("})\nSET ")

	firstSet := true
	writeSet := func(nodeProp, rowKey string) {
		if !firstSet {
			b.WriteString(",\n    ")
		}
		firstSet = false
		b.WriteString("n.")
		b.WriteString(nodeProp)
		b.WriteString(" = row.")
		b.WriteString(rowKey)
	}

	for _, binding := range properties {
		writeSet(binding.nodeProp, binding.rowKey)
	}
	for _, provProp := range provenanceProperties {
		writeSet(provenancePrefix+provProp, provProp)
	}
	return b.String()
}

// WriteNodeProperties updates rule-pack-owned properties and standardized
// provenance fields on existing nodes matching spec. Missing nodes are never
// fabricated. Dispatches via GroupExecutor when supported.
func (w *GenericNodePropertyWriter) WriteNodeProperties(
	ctx context.Context,
	spec NodePropertyWriteSpec,
	rows []map[string]any,
	prov Provenance,
) error {
	stmts, err := w.buildNodePropertyStatements(ctx, spec, rows, prov)
	if err != nil {
		return err
	}
	return dispatchUpsert(ctx, w.executor, stmts)
}

// WriteNodePropertiesCounted is WriteNodeProperties that reports how many rows
// matched an existing node and were written. A row whose node does not exist
// matches nothing, so the caller can tell submitted from written rows. The
// executor chain must support counted writes; otherwise it fails closed with
// sourcecypher.ErrCountedWriteUnsupported instead of running an unverifiable
// write.
func (w *GenericNodePropertyWriter) WriteNodePropertiesCounted(
	ctx context.Context,
	spec NodePropertyWriteSpec,
	rows []map[string]any,
	prov Provenance,
) (int64, error) {
	stmts, err := w.buildNodePropertyStatements(ctx, spec, rows, prov)
	if err != nil {
		return 0, err
	}
	// n is still in scope after the optional search-key clause, so the count
	// reads the matched node, not the row.
	for i := range stmts {
		stmts[i].Cypher += nodePropertyCountReturn
	}
	return dispatchCountedUpsert(ctx, w.executor, stmts)
}

// nodePropertyCountReturn ends a property update with the number of rows whose
// node matched.
const nodePropertyCountReturn = "\nRETURN count(n) AS " + sourcecypher.MatchedCountColumn

// buildNodePropertyStatements validates the inputs and shapes rows into
// batched upsert statements. It returns no statements when rows is empty or the
// existence gate filters every row out.
func (w *GenericNodePropertyWriter) buildNodePropertyStatements(
	ctx context.Context,
	spec NodePropertyWriteSpec,
	rows []map[string]any,
	prov Provenance,
) ([]sourcecypher.Statement, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	if w.executor == nil {
		return nil, fmt.Errorf("generic node property writer executor is required")
	}
	np, err := validateProvenance(prov, true)
	if err != nil {
		return nil, fmt.Errorf("generic node property writer: %w", err)
	}
	plan, err := w.compileNodePropertyPlan(spec)
	if err != nil {
		return nil, fmt.Errorf("generic node property writer: %w", err)
	}

	shaped := make([]map[string]any, 0, len(rows))
	for rowIdx, row := range rows {
		out := make(map[string]any, plan.rowCapacity)
		for _, idKey := range plan.identityKeys {
			val, idErr := validateNonEmptyIdentityValue(row, idKey, rowIdx, "generic node property", plan.label)
			if idErr != nil {
				return nil, idErr
			}
			out[idKey] = val
		}
		for _, binding := range plan.properties {
			if raw, present := row[binding.rowKey]; present {
				if sanitized, ok := sanitizeValue(raw); ok {
					out[binding.rowKey] = sanitized
					continue
				}
			}
			if binding.hasDefault {
				out[binding.rowKey] = binding.defVal
			} else {
				out[binding.rowKey] = nil
			}
		}
		stampProvenance(out, row, np, false)
		shaped = append(shaped, out)
	}

	if plan.useExistenceGate {
		filtered, filterErr := w.filterExistingNodes(ctx, plan, shaped)
		if filterErr != nil {
			return nil, fmt.Errorf("generic node property writer: %w", filterErr)
		}
		if len(filtered) == 0 {
			return nil, nil
		}
		shaped = filtered
	}

	stmts := sourcecypher.BuildBatchedStatements(plan.cypher, shaped, w.batchSize)
	for i := range stmts {
		batchRows := stmts[i].Parameters["rows"].([]map[string]any)
		stmts[i].Operation = sourcecypher.OperationCanonicalUpsert
		stmts[i].Parameters[sourcecypher.StatementMetadataPhaseKey] = plan.phase
		stmts[i].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = plan.label
		stmts[i].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
			"node_properties=%s rows=%d",
			plan.label,
			len(batchRows),
		)
	}
	return stmts, nil
}

func (w *GenericNodePropertyWriter) filterExistingNodes(
	ctx context.Context,
	plan *compiledNodePropertyPlan,
	rows []map[string]any,
) ([]map[string]any, error) {
	idKey := plan.identityKeys[0]
	candidateIDs := make([]any, 0, len(rows))
	for _, row := range rows {
		if id := row[idKey]; id != nil {
			candidateIDs = append(candidateIDs, id)
		}
	}
	if len(candidateIDs) == 0 {
		return nil, nil
	}
	records, err := w.reader.Run(ctx, plan.existenceCypher, map[string]any{
		"candidate_ids": candidateIDs,
	})
	if err != nil {
		return nil, fmt.Errorf("read existing %s identities: %w", plan.label, err)
	}
	existing := make(map[any]struct{}, len(records))
	for _, rec := range records {
		if val, ok := rec["existing_id"]; ok && val != nil {
			existing[val] = struct{}{}
		}
	}
	filtered := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if _, found := existing[row[idKey]]; found {
			filtered = append(filtered, row)
		}
	}
	return filtered, nil
}

func buildNodePropertyRemoveList(properties []string, provenancePrefix string) ([]string, error) {
	if err := ValidateProvenancePrefix(provenancePrefix); err != nil {
		return nil, err
	}
	if len(properties) == 0 {
		return nil, fmt.Errorf("node property retract requires at least one property")
	}
	seen := make(map[string]struct{}, len(properties)+len(provenanceProperties))
	removeProps := make([]string, 0, len(properties)+len(provenanceProperties))
	for _, prop := range properties {
		if err := ValidatePropertyName(prop); err != nil {
			return nil, err
		}
		if isProvenanceProperty(prop) {
			return nil, fmt.Errorf("node property %q collides with unprefixed primary node provenance", prop)
		}
		if _, dup := seen[prop]; dup {
			continue
		}
		seen[prop] = struct{}{}
		removeProps = append(removeProps, prop)
	}
	for _, pp := range provenanceProperties {
		full := provenancePrefix + pp
		if _, dup := seen[full]; dup {
			continue
		}
		seen[full] = struct{}{}
		removeProps = append(removeProps, full)
	}
	return removeProps, nil
}

// RetractNodeProperties removes rule-pack-owned properties and their
// standardized provenance properties from nodes of spec.Label fenced by
// scope_id and evidence_source (plus optional rule_pack). It uses REMOVE only,
// leaving nodes and unrelated properties intact, and always dispatches
// sequentially via Execute.
func (w *GenericNodePropertyWriter) RetractNodeProperties(ctx context.Context, spec NodePropertyRetractSpec) error {
	if len(spec.ScopeIDs) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("generic node property writer executor is required")
	}
	if err := ValidateLabel(spec.Label); err != nil {
		return fmt.Errorf("generic node property retract: %w", err)
	}
	evidenceSource := strings.TrimSpace(spec.EvidenceSource)
	if evidenceSource == "" {
		return fmt.Errorf("generic node property retract requires non-empty evidence_source")
	}
	removeProps, err := buildNodePropertyRemoveList(spec.Properties, spec.ProvenancePrefix)
	if err != nil {
		return fmt.Errorf("generic node property retract: %w", err)
	}
	rulePack := strings.TrimSpace(spec.RulePack)
	if err := requireAdoptRulePack(spec.AdoptLegacyUnpackedOwner, rulePack); err != nil {
		return err
	}
	phase := strings.TrimSpace(spec.Phase)
	if phase == "" {
		phase = defaultNodePropertyPhase
	}

	var b strings.Builder
	b.WriteString("MATCH (n:")
	b.WriteString(spec.Label)
	b.WriteString(")\nWHERE n.")
	b.WriteString(spec.ProvenancePrefix)
	b.WriteString(PropScopeID)
	b.WriteString(" IN $scope_ids\n  AND n.")
	b.WriteString(spec.ProvenancePrefix)
	b.WriteString(PropEvidenceSource)
	b.WriteString(" = $evidence_source")
	if rulePack != "" {
		b.WriteString("\n  AND ")
		b.WriteString(rulePackFence("n."+spec.ProvenancePrefix+PropRulePack, spec.AdoptLegacyUnpackedOwner))
	}
	b.WriteString("\nREMOVE ")
	for i, prop := range removeProps {
		if i > 0 {
			b.WriteString(",\n       ")
		}
		b.WriteString("n.")
		b.WriteString(prop)
	}

	params := map[string]any{
		"scope_ids":                                  slices.Clone(spec.ScopeIDs),
		"evidence_source":                            evidenceSource,
		sourcecypher.StatementMetadataPhaseKey:       phase,
		sourcecypher.StatementMetadataEntityLabelKey: spec.Label,
		sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
			"node_properties=%s retract scopes=%d generation=%s",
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

// RetractNodePropertiesByIDs removes rule-pack-owned properties anchored on
// indexed node identities (`WHERE n.<IdentityKey> IN $node_ids`) while still
// fencing by scope_id and evidence_source. Always dispatches sequentially via
// Execute, never ExecuteGroup.
func (w *GenericNodePropertyWriter) RetractNodePropertiesByIDs(
	ctx context.Context,
	spec NodePropertyRetractSpec,
	nodeIDs []string,
) error {
	if len(nodeIDs) == 0 || len(spec.ScopeIDs) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("generic node property writer executor is required")
	}
	if err := ValidateIdentityKeys(spec.Label, []string{spec.IdentityKey}); err != nil {
		return fmt.Errorf("generic node property retract by ids: %w", err)
	}
	evidenceSource := strings.TrimSpace(spec.EvidenceSource)
	if evidenceSource == "" {
		return fmt.Errorf("generic node property retract by ids requires non-empty evidence_source")
	}
	removeProps, err := buildNodePropertyRemoveList(spec.Properties, spec.ProvenancePrefix)
	if err != nil {
		return fmt.Errorf("generic node property retract by ids: %w", err)
	}
	rulePack := strings.TrimSpace(spec.RulePack)
	if err := requireAdoptRulePack(spec.AdoptLegacyUnpackedOwner, rulePack); err != nil {
		return err
	}
	phase := strings.TrimSpace(spec.Phase)
	if phase == "" {
		phase = defaultNodePropertyPhase
	}

	var b strings.Builder
	b.WriteString("MATCH (n:")
	b.WriteString(spec.Label)
	b.WriteString(")\nWHERE n.")
	b.WriteString(spec.IdentityKey)
	b.WriteString(" IN $node_ids\n  AND n.")
	b.WriteString(spec.ProvenancePrefix)
	b.WriteString(PropScopeID)
	b.WriteString(" IN $scope_ids\n  AND n.")
	b.WriteString(spec.ProvenancePrefix)
	b.WriteString(PropEvidenceSource)
	b.WriteString(" = $evidence_source")
	if rulePack != "" {
		b.WriteString("\n  AND ")
		b.WriteString(rulePackFence("n."+spec.ProvenancePrefix+PropRulePack, spec.AdoptLegacyUnpackedOwner))
	}
	b.WriteString("\nREMOVE ")
	for i, prop := range removeProps {
		if i > 0 {
			b.WriteString(",\n       ")
		}
		b.WriteString("n.")
		b.WriteString(prop)
	}
	cypher := b.String()

	batches := sourcecypher.ChunkStrings(nodeIDs, w.batchSize)
	stmts := make([]sourcecypher.Statement, 0, len(batches))
	for _, batch := range batches {
		params := map[string]any{
			"node_ids":                             batch,
			"scope_ids":                            slices.Clone(spec.ScopeIDs),
			"evidence_source":                      evidenceSource,
			sourcecypher.StatementMetadataPhaseKey: phase,
			sourcecypher.StatementMetadataEntityLabelKey: spec.Label,
			sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
				"node_properties=%s retract_by_ids scopes=%d ids=%d",
				spec.Label,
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
