// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/evaluator"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
)

const (
	correlationDSLWriterScope    = "acct"
	correlationDSLWriterEvidence = "correlation-dsl"
	correlationDSLDefaultLabel   = "CloudResource"
	correlationDSLIdentityKey    = "uid"
)

type recordingCypherExecutor struct {
	execute []sourcecypher.Statement
	groups  [][]sourcecypher.Statement
}

func (r *recordingCypherExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	r.execute = append(r.execute, stmt)
	return nil
}

func (r *recordingCypherExecutor) ExecuteGroup(_ context.Context, stmts []sourcecypher.Statement) error {
	cloned := make([]sourcecypher.Statement, len(stmts))
	copy(cloned, stmts)
	r.groups = append(r.groups, cloned)
	return nil
}

type memoryNode struct {
	props map[string]any
}

type writerGraph struct {
	exec        *recordingCypherExecutor
	nodes       *generic.GenericNodeWriter
	edges       *generic.GenericEdgeWriter
	props       *generic.GenericNodePropertyWriter
	store       map[string]*memoryNode
	prefix      string
	pack        string
	nodeKeys    map[string][]string
	edgeRelKeys map[string][]string
	retractIDs  map[string]string
}

func newWriterGraph(p pack.Pack) *writerGraph {
	exec := &recordingCypherExecutor{}
	nodeKeys := map[string][]string{}
	edgeRelKeys := map[string][]string{}
	for _, o := range p.Outputs {
		switch o.Kind {
		case pack.OutputNode, pack.OutputNodeProperties:
			if len(o.IdentityKeys) > 0 {
				nodeKeys[o.Label] = slices.Clone(o.IdentityKeys)
			}
		case pack.OutputEdge:
			if len(o.EdgeIdentityKeys) > 0 {
				edgeRelKeys[o.Label] = slices.Clone(o.EdgeIdentityKeys)
			}
		case pack.OutputFinding:
			// Admission-only; no graph writer identity keys.
		}
	}
	return &writerGraph{
		exec:        exec,
		nodes:       generic.NewGenericNodeWriterWithDialect(exec, 50, search.On),
		edges:       generic.NewGenericEdgeWriter(exec, 50),
		props:       generic.NewGenericNodePropertyWriterWithDialect(exec, 50, search.On),
		store:       map[string]*memoryNode{},
		prefix:      provenancePrefixForPack(p.Metadata.Name),
		pack:        p.Metadata.Name,
		nodeKeys:    nodeKeys,
		edgeRelKeys: edgeRelKeys,
		retractIDs:  map[string]string{},
	}
}

func (g *writerGraph) identityKeysFor(label string) []string {
	if keys, ok := g.nodeKeys[label]; ok && len(keys) > 0 {
		return keys
	}
	if label == "Repository" {
		return []string{"id"}
	}
	return []string{correlationDSLIdentityKey}
}

func (g *writerGraph) sourceLabelForEdge(res evaluator.Result, in evaluator.Intent) string {
	if lbl := endpointLabel(res, in.From); lbl != correlationDSLDefaultLabel {
		return lbl
	}
	if strings.HasPrefix(in.From, "repository:") {
		return "Repository"
	}
	return correlationDSLDefaultLabel
}

func (g *writerGraph) targetLabelForEdge(res evaluator.Result, in evaluator.Intent) string {
	if len(in.ToKeys) > 0 {
		for label, keys := range g.nodeKeys {
			if len(keys) == len(in.ToKeys) {
				match := true
				for _, k := range keys {
					if _, ok := in.ToKeys[k]; !ok {
						match = false
						break
					}
				}
				if match {
					return label
				}
			}
		}
	}
	return endpointLabel(res, in.To)
}

func identitySignature(keys []string, row map[string]any) string {
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+fmt.Sprint(row[k]))
	}
	return strings.Join(parts, "\x00")
}

func provenancePrefixForPack(name string) string {
	if name == "ec2_block_device_kms_posture" {
		return "ec2_block_device_kms_"
	}
	if strings.TrimSpace(name) == "" {
		return "correlation_dsl_"
	}
	return name + "_"
}

func writerProvenance(packName, packVersion string) generic.Provenance {
	return generic.Provenance{
		ScopeID:         correlationDSLWriterScope,
		GenerationID:    "gen-1",
		EvidenceSource:  correlationDSLWriterEvidence,
		TruthLevel:      generic.TruthLevelDerived,
		RulePack:        packName,
		RulePackVersion: packVersion,
	}
}

func endpointLabel(res evaluator.Result, id string) string {
	for _, in := range res.Intents {
		if in.Kind == evaluator.IntentNode && in.ID == id && in.Label != "" {
			return in.Label
		}
	}
	return correlationDSLDefaultLabel
}

func nodeStoreKey(label, uid string) string {
	return label + "\x00" + uid
}

func (g *writerGraph) seedPrimary(label, uid string) {
	key := nodeStoreKey(label, uid)
	if _, ok := g.store[key]; ok {
		return
	}
	g.store[key] = &memoryNode{props: map[string]any{
		generic.PropScopeID:        correlationDSLWriterScope,
		generic.PropEvidenceSource: "inventory",
		generic.PropTruthLevel:     string(generic.TruthLevelDerived),
	}}
}

func (g *writerGraph) applyResult(ctx context.Context, res evaluator.Result) error {
	prov := writerProvenance(res.PackName, res.PackVersion)
	nodeLabels := map[string][]map[string]any{}
	edgeRows := map[string][]map[string]any{}
	edgeMeta := map[string][3]string{}
	propRows := map[string][]map[string]any{}
	propNames := map[string][]string{}

	for _, in := range res.Intents {
		if !isGraphIntent(in.Kind) || in.Kind == evaluator.IntentFinding {
			continue
		}
		switch in.Kind {
		case evaluator.IntentNode:
			label := in.Label
			if label == "" {
				label = correlationDSLDefaultLabel
			}
			keys := g.identityKeysFor(label)
			row := make(map[string]any, len(in.Properties)+1)
			for k, v := range in.Properties {
				row[k] = v
			}
			if len(keys) == 1 {
				row[keys[0]] = in.ID
			}
			nodeLabels[label] = append(nodeLabels[label], row)
			g.seedPrimary(label, in.ID)
		case evaluator.IntentEdge:
			srcLabel := g.sourceLabelForEdge(res, in)
			tgtLabel := g.targetLabelForEdge(res, in)
			srcKeys := g.identityKeysFor(srcLabel)
			tgtKeys := g.identityKeysFor(tgtLabel)
			edgeType := in.Label
			key := srcLabel + "\x00" + tgtLabel + "\x00" + edgeType
			edgeMeta[key] = [3]string{srcLabel, tgtLabel, edgeType}
			row := make(map[string]any, len(srcKeys)+len(tgtKeys)+len(in.Properties))
			if len(in.FromKeys) > 0 {
				for _, k := range srcKeys {
					row["source_"+k] = in.FromKeys[k]
				}
			} else {
				row["source_"+srcKeys[0]] = in.From
			}
			if len(in.ToKeys) > 0 {
				for _, k := range tgtKeys {
					row["target_"+k] = in.ToKeys[k]
				}
			} else {
				row["target_"+tgtKeys[0]] = in.To
			}
			for k, v := range in.Properties {
				row[k] = v
			}
			edgeRows[key] = append(edgeRows[key], row)
			g.seedPrimary(srcLabel, in.From)
			g.seedPrimary(tgtLabel, in.To)
		case evaluator.IntentNodeProperties:
			label := in.Label
			if label == "" {
				label = correlationDSLDefaultLabel
			}
			g.seedPrimary(label, in.ID)
			row := map[string]any{correlationDSLIdentityKey: in.ID}
			names := propNames[label]
			for k, v := range in.Properties {
				row[k] = v
				names = appendUnique(names, k)
			}
			propNames[label] = names
			propRows[label] = append(propRows[label], row)
		case evaluator.IntentFinding, evaluator.IntentAdmissionDecision:
			continue
		}
	}
	for label, rows := range nodeLabels {
		keys := g.identityKeysFor(label)
		spec := generic.NodeWriteSpec{
			Label:        label,
			IdentityKeys: keys,
			Properties:   propertyNamesFromRows(rows, keys...),
		}
		if err := g.nodes.WriteNodes(ctx, spec, rows, prov); err != nil {
			return fmt.Errorf("generic node write %s: %w", label, err)
		}
	}
	for key, rows := range edgeRows {
		meta := edgeMeta[key]
		srcKeys := g.identityKeysFor(meta[0])
		tgtKeys := g.identityKeysFor(meta[1])
		skip := make([]string, 0, len(srcKeys)+len(tgtKeys))
		for _, k := range srcKeys {
			skip = append(skip, "source_"+k)
		}
		for _, k := range tgtKeys {
			skip = append(skip, "target_"+k)
		}
		spec := generic.EdgeWriteSpec{
			SourceLabel:              meta[0],
			TargetLabel:              meta[1],
			SourceIdentityKeys:       srcKeys,
			TargetIdentityKeys:       tgtKeys,
			EdgeType:                 meta[2],
			RelationshipIdentityKeys: g.edgeRelKeys[meta[2]],
			Properties:               propertyNamesFromRows(rows, skip...),
		}
		if err := g.edges.WriteEdges(ctx, spec, rows, prov); err != nil {
			return fmt.Errorf("generic edge write %s: %w", meta[2], err)
		}
	}
	for label, rows := range propRows {
		if g.prefix == "" {
			return fmt.Errorf("generic node property write requires non-empty ProvenancePrefix")
		}
		spec := generic.NodePropertyWriteSpec{
			Label:            label,
			IdentityKeys:     []string{correlationDSLIdentityKey},
			Properties:       propNames[label],
			ProvenancePrefix: g.prefix,
		}
		if err := g.props.WriteNodeProperties(ctx, spec, rows, prov); err != nil {
			return fmt.Errorf("generic node property write %s: %w", label, err)
		}
		g.applyPropertyRows(label, rows)
	}
	return nil
}

func (g *writerGraph) retractResult(ctx context.Context, initial, remaining evaluator.Result, retractedIDs, siblingIDs []string) error {
	live := liveRetractionKeys(remaining)
	var retractNodes []evaluator.Intent
	var retractEdges []evaluator.Intent
	var retractProps []evaluator.Intent
	for _, in := range initial.Intents {
		if !isGraphIntent(in.Kind) || in.Kind == evaluator.IntentFinding {
			continue
		}
		if _, keep := live[in.RetractionKey]; keep {
			continue
		}
		switch in.Kind {
		case evaluator.IntentNode:
			retractNodes = append(retractNodes, in)
		case evaluator.IntentEdge:
			retractEdges = append(retractEdges, in)
		case evaluator.IntentNodeProperties:
			retractProps = append(retractProps, in)
		case evaluator.IntentFinding, evaluator.IntentAdmissionDecision:
			continue
		}
	}

	beforeRetract := len(g.exec.execute)
	for _, in := range retractProps {
		label := in.Label
		if label == "" {
			label = correlationDSLDefaultLabel
		}
		names := make([]string, 0, len(in.Properties))
		for k := range in.Properties {
			names = append(names, k)
		}
		spec := generic.NodePropertyRetractSpec{
			Label:            label,
			IdentityKey:      correlationDSLIdentityKey,
			Properties:       names,
			ProvenancePrefix: g.prefix,
			ScopeIDs:         []string{correlationDSLWriterScope},
			EvidenceSource:   correlationDSLWriterEvidence,
			RulePack:         initial.PackName,
		}
		if err := g.props.RetractNodePropertiesByIDs(ctx, spec, []string{in.ID}); err != nil {
			return fmt.Errorf("generic node property retract %s: %w", in.ID, err)
		}
		g.removePrefixedProperties(label, in.ID, names)
	}
	for _, in := range retractEdges {
		srcLabel := g.sourceLabelForEdge(initial, in)
		tgtLabel := g.targetLabelForEdge(initial, in)
		srcKeys := g.identityKeysFor(srcLabel)
		spec := generic.EdgeRetractSpec{
			SourceLabel:       srcLabel,
			TargetLabel:       tgtLabel,
			EdgeTypes:         []string{in.Label},
			SourceIdentityKey: srcKeys[0],
			ScopeIDs:          []string{correlationDSLWriterScope},
			EvidenceSource:    correlationDSLWriterEvidence,
			RulePack:          initial.PackName,
		}
		if err := g.edges.RetractEdgesBySourceIDs(ctx, spec, []string{in.From}); err != nil {
			return fmt.Errorf("generic edge retract %s: %w", in.ID, err)
		}
	}
	nodesByLabel := map[string][]map[string]any{}
	for _, in := range retractNodes {
		label := in.Label
		if label == "" {
			label = correlationDSLDefaultLabel
		}
		keys := g.identityKeysFor(label)
		identity := make(map[string]any, len(keys))
		if len(keys) == 1 {
			identity[keys[0]] = in.ID
		} else {
			for _, k := range keys {
				identity[k] = in.Properties[k]
			}
		}
		g.retractIDs[label+"\x00"+identitySignature(keys, identity)] = in.ID
		nodesByLabel[label] = append(nodesByLabel[label], identity)
	}
	for label, identities := range nodesByLabel {
		keys := g.identityKeysFor(label)
		spec := generic.NodeRetractSpec{
			Label:          label,
			IdentityKeys:   keys,
			ScopeIDs:       []string{correlationDSLWriterScope},
			EvidenceSource: correlationDSLWriterEvidence,
			RulePack:       initial.PackName,
		}
		if err := g.nodes.RetractNodes(ctx, spec, identities); err != nil {
			return fmt.Errorf("generic node retract %s: %w", label, err)
		}
		for _, identity := range identities {
			id := g.retractIDs[label+"\x00"+identitySignature(keys, identity)]
			delete(g.store, nodeStoreKey(label, id))
		}
	}
	return g.assertRetractsRecorded(beforeRetract, len(retractNodes)+len(retractEdges)+len(retractProps), initial.PackName, retractedIDs, siblingIDs)
}

func (g *writerGraph) applyPropertyRows(label string, rows []map[string]any) {
	for _, row := range rows {
		uid := fmt.Sprint(row[correlationDSLIdentityKey])
		g.seedPrimary(label, uid)
		node := g.store[nodeStoreKey(label, uid)]
		for k, v := range row {
			if k == correlationDSLIdentityKey {
				continue
			}
			node.props[k] = v
		}
		for _, prov := range []string{
			generic.PropScopeID, generic.PropGenerationID, generic.PropEvidenceSource,
			generic.PropTruthLevel, generic.PropSourceFactID, generic.PropRulePack, generic.PropRulePackVersion,
		} {
			node.props[g.prefix+prov] = correlationDSLWriterScope
		}
	}
}

func (g *writerGraph) removePrefixedProperties(label, uid string, names []string) {
	node := g.store[nodeStoreKey(label, uid)]
	if node == nil {
		return
	}
	for _, name := range names {
		delete(node.props, name)
	}
	for _, prov := range []string{
		generic.PropScopeID, generic.PropGenerationID, generic.PropEvidenceSource,
		generic.PropTruthLevel, generic.PropSourceFactID, generic.PropRulePack, generic.PropRulePackVersion,
	} {
		delete(node.props, g.prefix+prov)
	}
}

func (g *writerGraph) assertPrimaryProvenance(label, uid string, retracted bool) error {
	node := g.store[nodeStoreKey(label, uid)]
	if node == nil {
		return fmt.Errorf("node %s %s missing after property retraction", label, uid)
	}
	if node.props[generic.PropScopeID] != correlationDSLWriterScope {
		return fmt.Errorf("primary scope_id on %s %s = %v, want %s", label, uid, node.props[generic.PropScopeID], correlationDSLWriterScope)
	}
	if node.props[generic.PropEvidenceSource] != "inventory" {
		return fmt.Errorf("primary evidence_source on %s %s = %v, want inventory", label, uid, node.props[generic.PropEvidenceSource])
	}
	_, still := node.props[g.prefix+generic.PropScopeID]
	if retracted && still {
		return fmt.Errorf("prefixed provenance %s%s survived REMOVE on %s %s", g.prefix, generic.PropScopeID, label, uid)
	}
	if !retracted && !still {
		return fmt.Errorf("sibling %s %s lost prefixed provenance %s%s", label, uid, g.prefix, generic.PropScopeID)
	}
	return nil
}

func (g *writerGraph) assertRetractsRecorded(before, wantWrites int, packName string, retractedIDs, siblingIDs []string) error {
	got := g.exec.execute[before:]
	if wantWrites == 0 {
		if len(got) != 0 {
			return fmt.Errorf("generic retract dispatched %d Execute statements, want 0", len(got))
		}
		return nil
	}
	if len(got) == 0 {
		return fmt.Errorf("generic retract dispatched zero Execute statements")
	}
	seen := map[string]struct{}{}
	for _, stmt := range got {
		if stmt.Operation != sourcecypher.OperationCanonicalRetract {
			return fmt.Errorf("retract operation = %q, want %q", stmt.Operation, sourcecypher.OperationCanonicalRetract)
		}
		cypher := stmt.Cypher
		if !strings.Contains(cypher, "DETACH DELETE") && !strings.Contains(cypher, "DELETE rel") && !strings.Contains(cypher, "REMOVE ") {
			return fmt.Errorf("retract cypher missing DETACH DELETE, DELETE rel, or REMOVE:\n%s", cypher)
		}
		if strings.Contains(cypher, "REMOVE ") {
			if strings.Contains(cypher, "n.scope_id") || strings.Contains(cypher, "REMOVE n.evidence_source") {
				return fmt.Errorf("property REMOVE touched primary provenance:\n%s", cypher)
			}
			if g.prefix != "" && !strings.Contains(cypher, g.prefix) {
				return fmt.Errorf("property REMOVE missing ProvenancePrefix %q:\n%s", g.prefix, cypher)
			}
		}
		if err := assertRetractFences(stmt, packName, g.prefix); err != nil {
			return err
		}
		for _, id := range g.statementTargetIDs(stmt) {
			seen[id] = struct{}{}
			for _, siblingID := range siblingIDs {
				if id == siblingID {
					return fmt.Errorf("retract statement targeted sibling id %s", siblingID)
				}
			}
		}
	}
	for _, id := range retractedIDs {
		if _, ok := seen[id]; !ok {
			return fmt.Errorf("retract statements missing target id %s", id)
		}
	}
	return nil
}

func assertRetractFences(stmt sourcecypher.Statement, packName, propPrefix string) error {
	if got, _ := stmt.Parameters["rule_pack"].(string); got != packName {
		return fmt.Errorf("retract rule_pack = %v, want %s", stmt.Parameters["rule_pack"], packName)
	}
	if got, _ := stmt.Parameters["evidence_source"].(string); got != correlationDSLWriterEvidence {
		return fmt.Errorf("retract evidence_source = %v, want %s", stmt.Parameters["evidence_source"], correlationDSLWriterEvidence)
	}
	scopeIDs := paramStrings(stmt.Parameters["scope_ids"])
	if len(scopeIDs) == 0 {
		return fmt.Errorf("retract scope_ids missing")
	}
	found := false
	for _, scopeID := range scopeIDs {
		if scopeID == correlationDSLWriterScope {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("retract scope_ids = %v, want %s", scopeIDs, correlationDSLWriterScope)
	}
	var scopeClause, evidenceClause, packClause, actionClause, whereAnchor, matchAnchor string
	var requireSourceIn bool
	switch {
	case strings.Contains(stmt.Cypher, "DELETE rel"):
		actionClause = "\nDELETE rel"
		requireSourceIn = true
		scopeClause = "rel.scope_id IN $scope_ids"
		evidenceClause = "rel.evidence_source = $evidence_source"
		packClause = "rel.rule_pack = $rule_pack"
	case strings.Contains(stmt.Cypher, "DETACH DELETE"):
		actionClause = "\nDETACH DELETE"
		matchAnchor = ": row."
		scopeClause = "n.scope_id IN $scope_ids"
		evidenceClause = "n.evidence_source = $evidence_source"
		packClause = "n.rule_pack = $rule_pack"
	case strings.Contains(stmt.Cypher, "REMOVE "):
		actionClause = "\nREMOVE "
		whereAnchor = fmt.Sprintf("n.%s IN $node_ids", correlationDSLIdentityKey)
		scopeClause = fmt.Sprintf("n.%sscope_id IN $scope_ids", propPrefix)
		evidenceClause = fmt.Sprintf("n.%sevidence_source = $evidence_source", propPrefix)
		packClause = fmt.Sprintf("n.%srule_pack = $rule_pack", propPrefix)
	default:
		return fmt.Errorf("unrecognized retract statement shape for Cypher fence verification:\n%s", stmt.Cypher)
	}
	whereStart := strings.Index(stmt.Cypher, "\nWHERE ")
	if whereStart < 0 {
		return fmt.Errorf("retract cypher missing WHERE clause:\n%s", stmt.Cypher)
	}
	if matchAnchor != "" {
		head := stmt.Cypher[:whereStart]
		if !strings.Contains(head, "UNWIND $rows AS row") || !strings.Contains(head, matchAnchor) {
			return fmt.Errorf("retract cypher missing UNWIND/MATCH id anchor %q:\n%s", matchAnchor, stmt.Cypher)
		}
	}
	rest := stmt.Cypher[whereStart+len("\nWHERE "):]
	actionIdx := strings.Index(rest, actionClause)
	if actionIdx < 0 {
		return fmt.Errorf("retract cypher missing action %q after WHERE:\n%s", strings.TrimSpace(actionClause), stmt.Cypher)
	}
	whereBlock := rest[:actionIdx]
	for _, token := range strings.Fields(whereBlock) {
		if strings.EqualFold(token, "OR") {
			return fmt.Errorf("retract cypher WHERE clause contains disjunctive OR:\n%s", stmt.Cypher)
		}
	}
	conjuncts := map[string]struct{}{}
	hasSourceIn := false
	for _, line := range strings.Split(whereBlock, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "AND ") {
			trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "AND "))
		}
		if strings.HasPrefix(trimmed, "source.") && strings.HasSuffix(trimmed, " IN $source_ids") {
			hasSourceIn = true
		}
		conjuncts[trimmed] = struct{}{}
	}
	if requireSourceIn && !hasSourceIn {
		return fmt.Errorf("retract cypher WHERE clause missing source.<key> IN $source_ids anchor:\n%s", stmt.Cypher)
	}
	required := []string{scopeClause, evidenceClause, packClause}
	if whereAnchor != "" {
		required = append([]string{whereAnchor}, required...)
	}
	for _, clause := range required {
		if _, ok := conjuncts[clause]; !ok {
			return fmt.Errorf("retract cypher WHERE clause missing conjunctive fence %q:\n%s", clause, stmt.Cypher)
		}
	}
	return nil
}

func (g *writerGraph) statementTargetIDs(stmt sourcecypher.Statement) []string {
	var ids []string
	ids = append(ids, paramStrings(stmt.Parameters["source_ids"])...)
	ids = append(ids, paramStrings(stmt.Parameters["node_ids"])...)
	label, _ := stmt.Parameters[sourcecypher.StatementMetadataEntityLabelKey].(string)
	keys := g.identityKeysFor(label)
	resolveRow := func(row map[string]any) {
		if id, ok := g.retractIDs[label+"\x00"+identitySignature(keys, row)]; ok && id != "" {
			ids = append(ids, id)
			return
		}
		if len(keys) == 1 {
			if val, ok := row[keys[0]]; ok {
				ids = append(ids, fmt.Sprint(val))
			}
		}
	}
	switch rows := stmt.Parameters["rows"].(type) {
	case []map[string]any:
		for _, row := range rows {
			resolveRow(row)
		}
	case []any:
		for _, item := range rows {
			row, _ := item.(map[string]any)
			resolveRow(row)
		}
	}
	return ids
}

func paramStrings(v any) []string {
	switch typed := v.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			out = append(out, fmt.Sprint(item))
		}
		return out
	default:
		return nil
	}
}

func propertyNamesFromRows(rows []map[string]any, skip ...string) []string {
	skipSet := map[string]struct{}{correlationDSLIdentityKey: {}}
	for _, key := range skip {
		skipSet[key] = struct{}{}
	}
	var names []string
	for _, row := range rows {
		for k := range row {
			if _, ignored := skipSet[k]; ignored {
				continue
			}
			names = appendUnique(names, k)
		}
	}
	return names
}

func appendUnique(in []string, value string) []string {
	for _, existing := range in {
		if existing == value {
			return in
		}
	}
	return append(in, value)
}
