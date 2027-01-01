// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"context"
	"fmt"
	"strings"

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
	exec   *recordingCypherExecutor
	nodes  *generic.GenericNodeWriter
	edges  *generic.GenericEdgeWriter
	props  *generic.GenericNodePropertyWriter
	store  map[string]*memoryNode
	prefix string
	pack   string
}

func newWriterGraph(packName string) *writerGraph {
	exec := &recordingCypherExecutor{}
	return &writerGraph{
		exec:   exec,
		nodes:  generic.NewGenericNodeWriterWithDialect(exec, 50, search.On),
		edges:  generic.NewGenericEdgeWriter(exec, 50),
		props:  generic.NewGenericNodePropertyWriterWithDialect(exec, 50, search.On),
		store:  map[string]*memoryNode{},
		prefix: provenancePrefixForPack(packName),
		pack:   packName,
	}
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
			row := map[string]any{correlationDSLIdentityKey: in.ID}
			for k, v := range in.Properties {
				row[k] = v
			}
			nodeLabels[label] = append(nodeLabels[label], row)
			g.seedPrimary(label, in.ID)
		case evaluator.IntentEdge:
			srcLabel := endpointLabel(res, in.From)
			tgtLabel := endpointLabel(res, in.To)
			edgeType := in.Label
			key := srcLabel + "\x00" + tgtLabel + "\x00" + edgeType
			edgeMeta[key] = [3]string{srcLabel, tgtLabel, edgeType}
			row := map[string]any{
				"source_" + correlationDSLIdentityKey: in.From,
				"target_" + correlationDSLIdentityKey: in.To,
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
		spec := generic.NodeWriteSpec{
			Label:        label,
			IdentityKeys: []string{correlationDSLIdentityKey},
			Properties:   propertyNamesFromRows(rows),
		}
		if err := g.nodes.WriteNodes(ctx, spec, rows, prov); err != nil {
			return fmt.Errorf("generic node write %s: %w", label, err)
		}
	}
	for key, rows := range edgeRows {
		meta := edgeMeta[key]
		spec := generic.EdgeWriteSpec{
			SourceLabel:        meta[0],
			TargetLabel:        meta[1],
			SourceIdentityKeys: []string{correlationDSLIdentityKey},
			TargetIdentityKeys: []string{correlationDSLIdentityKey},
			EdgeType:           meta[2],
			Properties:         propertyNamesFromRows(rows, "source_"+correlationDSLIdentityKey, "target_"+correlationDSLIdentityKey),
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
		srcLabel := endpointLabel(initial, in.From)
		tgtLabel := endpointLabel(initial, in.To)
		spec := generic.EdgeRetractSpec{
			SourceLabel:       srcLabel,
			TargetLabel:       tgtLabel,
			EdgeTypes:         []string{in.Label},
			SourceIdentityKey: correlationDSLIdentityKey,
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
		nodesByLabel[label] = append(nodesByLabel[label], map[string]any{correlationDSLIdentityKey: in.ID})
	}
	for label, identities := range nodesByLabel {
		spec := generic.NodeRetractSpec{
			Label:          label,
			IdentityKeys:   []string{correlationDSLIdentityKey},
			ScopeIDs:       []string{correlationDSLWriterScope},
			EvidenceSource: correlationDSLWriterEvidence,
			RulePack:       initial.PackName,
		}
		if err := g.nodes.RetractNodes(ctx, spec, identities); err != nil {
			return fmt.Errorf("generic node retract %s: %w", label, err)
		}
		for _, identity := range identities {
			delete(g.store, nodeStoreKey(label, fmt.Sprint(identity[correlationDSLIdentityKey])))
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
		for _, id := range statementTargetIDs(stmt) {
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
	switch {
	case strings.Contains(stmt.Cypher, "DELETE rel"):
		actionClause = "\nDELETE rel"
		whereAnchor = fmt.Sprintf("source.%s IN $source_ids", correlationDSLIdentityKey)
		scopeClause = "rel.scope_id IN $scope_ids"
		evidenceClause = "rel.evidence_source = $evidence_source"
		packClause = "coalesce(rel.rule_pack, $rule_pack) = $rule_pack"
	case strings.Contains(stmt.Cypher, "DETACH DELETE"):
		actionClause = "\nDETACH DELETE"
		matchAnchor = fmt.Sprintf("{%s: row.%s})", correlationDSLIdentityKey, correlationDSLIdentityKey)
		scopeClause = "n.scope_id IN $scope_ids"
		evidenceClause = "n.evidence_source = $evidence_source"
		packClause = "coalesce(n.rule_pack, $rule_pack) = $rule_pack"
	case strings.Contains(stmt.Cypher, "REMOVE "):
		actionClause = "\nREMOVE "
		whereAnchor = fmt.Sprintf("n.%s IN $node_ids", correlationDSLIdentityKey)
		scopeClause = fmt.Sprintf("n.%sscope_id IN $scope_ids", propPrefix)
		evidenceClause = fmt.Sprintf("n.%sevidence_source = $evidence_source", propPrefix)
		packClause = fmt.Sprintf("coalesce(n.%srule_pack, $rule_pack) = $rule_pack", propPrefix)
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
	for _, line := range strings.Split(whereBlock, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "AND ") {
			trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "AND "))
		}
		conjuncts[trimmed] = struct{}{}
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

func statementTargetIDs(stmt sourcecypher.Statement) []string {
	var ids []string
	ids = append(ids, paramStrings(stmt.Parameters["source_ids"])...)
	ids = append(ids, paramStrings(stmt.Parameters["node_ids"])...)
	switch rows := stmt.Parameters["rows"].(type) {
	case []map[string]any:
		for _, row := range rows {
			if uid, ok := row[correlationDSLIdentityKey]; ok {
				ids = append(ids, fmt.Sprint(uid))
			}
		}
	case []any:
		for _, item := range rows {
			row, _ := item.(map[string]any)
			if uid, ok := row[correlationDSLIdentityKey]; ok {
				ids = append(ids, fmt.Sprint(uid))
			}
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
