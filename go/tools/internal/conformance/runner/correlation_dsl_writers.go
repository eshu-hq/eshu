// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack/evaluator"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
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

func writerEdgeType(label string) string {
	if edgetype.IsRegistered(label) {
		return label
	}
	switch label {
	case "USES_INSTANCE_PROFILE":
		return string(edgetype.UsesProfile)
	case "INSTANCE_PROFILE_ASSUMES_ROLE":
		return string(edgetype.HasRole)
	default:
		return label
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
			edgeType := writerEdgeType(in.Label)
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

func (g *writerGraph) retractResult(ctx context.Context, initial, remaining evaluator.Result) error {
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
			EdgeTypes:         []string{writerEdgeType(in.Label)},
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
	return g.assertRetractsRecorded(beforeRetract, len(retractNodes)+len(retractEdges)+len(retractProps))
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

func (g *writerGraph) assertRetractsRecorded(before, wantWrites int) error {
	if wantWrites == 0 {
		return nil
	}
	got := g.exec.execute[before:]
	if len(got) == 0 {
		return fmt.Errorf("generic retract dispatched zero Execute statements")
	}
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
	}
	return nil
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

type echoExistingNodes struct{}

func (echoExistingNodes) Run(_ context.Context, _ string, params map[string]any) ([]map[string]any, error) {
	candidates, _ := params["candidate_ids"].([]any)
	rows := make([]map[string]any, 0, len(candidates))
	for _, candidate := range candidates {
		rows = append(rows, map[string]any{"existing_id": candidate})
	}
	return rows, nil
}

// exerciseGenericWriterSurface keeps the remaining generic writer entrypoints
// reachable from this tools-module suite: dialect constructors, scope-wide
// retracts, existence-gated property writes, and row-token validation.
func exerciseGenericWriterSurface(ctx context.Context) error {
	exec := &recordingCypherExecutor{}
	nodes := generic.NewGenericNodeWriter(exec, 50)
	_ = generic.NewGenericNodeWriterWithDialect(exec, 50, search.Off)
	edges := generic.NewGenericEdgeWriter(exec, 50)
	props := generic.NewGenericNodePropertyWriter(exec, 50)
	_ = generic.NewGenericNodePropertyWriterWithDialect(exec, 50, search.Off)
	gated := generic.NewGenericNodePropertyWriterWithExistenceReader(exec, echoExistingNodes{}, 50, search.Off)
	if _, err := generic.ValidateRowToken(map[string]any{"token": "uid"}, "token", map[string]struct{}{"uid": {}}, "correlation-dsl"); err != nil {
		return fmt.Errorf("ValidateRowToken: %w", err)
	}
	prov := writerProvenance("correlation_dsl", "1.0.0")
	if err := gated.WriteNodeProperties(ctx, generic.NodePropertyWriteSpec{
		Label:            correlationDSLDefaultLabel,
		IdentityKeys:     []string{correlationDSLIdentityKey},
		Properties:       []string{"ec2_block_device_kms_state"},
		ProvenancePrefix: "ec2_block_device_kms_",
	}, []map[string]any{{correlationDSLIdentityKey: "surface-node", "ec2_block_device_kms_state": "kms_encrypted"}}, prov); err != nil {
		return fmt.Errorf("existence-gated property write: %w", err)
	}
	if err := nodes.RetractNodesByScope(ctx, generic.NodeRetractSpec{
		Label:          correlationDSLDefaultLabel,
		ScopeIDs:       []string{correlationDSLWriterScope},
		EvidenceSource: correlationDSLWriterEvidence,
	}); err != nil {
		return fmt.Errorf("scope node retract: %w", err)
	}
	if err := edges.RetractEdges(ctx, generic.EdgeRetractSpec{
		SourceLabel:    correlationDSLDefaultLabel,
		TargetLabel:    correlationDSLDefaultLabel,
		EdgeTypes:      []string{string(edgetype.UsesProfile)},
		ScopeIDs:       []string{correlationDSLWriterScope},
		EvidenceSource: correlationDSLWriterEvidence,
	}); err != nil {
		return fmt.Errorf("scope edge retract: %w", err)
	}
	if err := props.RetractNodeProperties(ctx, generic.NodePropertyRetractSpec{
		Label:            correlationDSLDefaultLabel,
		Properties:       []string{"ec2_block_device_kms_state"},
		ProvenancePrefix: "ec2_block_device_kms_",
		ScopeIDs:         []string{correlationDSLWriterScope},
		EvidenceSource:   correlationDSLWriterEvidence,
	}); err != nil {
		return fmt.Errorf("scope property retract: %w", err)
	}
	return nil
}

func appendUnique(in []string, value string) []string {
	for _, existing := range in {
		if existing == value {
			return in
		}
	}
	return append(in, value)
}
