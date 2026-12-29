// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supplychain

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	graphmodel "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// Phase is the statement-metadata phase every statement of this writer
// carries.
const Phase = "supply_chain_graph"

// Writer persists the supply-chain graph families and the advisory group
// impact edges. It implements graphmodel.Writer and advisorygroup's
// ImpactWriter.
type Writer struct {
	executor  sourcecypher.Executor
	batchSize int
}

// NewEvidenceGraphWriter returns a Writer backed by executor. A batchSize of 0 or less
// uses sourcecypher.DefaultBatchSize.
func NewEvidenceGraphWriter(executor sourcecypher.Executor, batchSize int) *Writer {
	if batchSize <= 0 {
		batchSize = sourcecypher.DefaultBatchSize
	}
	return &Writer{executor: executor, batchSize: batchSize}
}

// WriteSBOMAttestationGraph writes the SBOMDocument and Attestation family.
func (w *Writer) WriteSBOMAttestationGraph(ctx context.Context, write graphmodel.Write) (graphmodel.WriteStats, error) {
	return w.write(ctx, graphmodel.FamilySBOMAttestation, write)
}

// WriteCICDGraph writes the CIRun and CIDeployment family.
func (w *Writer) WriteCICDGraph(ctx context.Context, write graphmodel.Write) (graphmodel.WriteStats, error) {
	return w.write(ctx, graphmodel.FamilyCICD, write)
}

// WriteSecurityAlertGraph writes the SecurityAlert family.
func (w *Writer) WriteSecurityAlertGraph(ctx context.Context, write graphmodel.Write) (graphmodel.WriteStats, error) {
	return w.write(ctx, graphmodel.FamilySecurityAlert, write)
}

// write validates the whole write before any statement runs, then executes
// the family's statements label by label in vocabulary order: for each label
// the SBOM component retracts (SBOMDocument only), node create, node update,
// edge merges, component merges, and the owned-edge retract; deletions run
// last. Every image-anchored step runs once per image label
// (:ContainerImage, then :ContainerImageIndex), each a digest-index seek. Statements execute one at a time: the retracts complement a keep
// parameter, so they must not ride a grouped transaction retry.
//
// The node update and node delete statements report how many rows the stored
// fence rejected. When the executor implements
// sourcecypher.CountedWriteExecutor they run through ExecuteCountedWrite and
// the sum is WriteStats.FenceRejected; otherwise, or once the chain reports
// sourcecypher.ErrCountedWriteUnsupported, they run through Execute and the
// count stays 0. Either path stamps the same driver counters.
func (w *Writer) write(ctx context.Context, family string, write graphmodel.Write) (graphmodel.WriteStats, error) {
	if w == nil || w.executor == nil {
		return graphmodel.WriteStats{}, fmt.Errorf("supply-chain graph writer executor is required")
	}
	if write.Family != family {
		return graphmodel.WriteStats{}, fmt.Errorf("supply-chain graph write family %q sent to the %q port", write.Family, family)
	}
	stmts, err := w.statements(write)
	if err != nil {
		return graphmodel.WriteStats{}, err
	}
	collector := sourcecypher.NewFilteredWriteCountsCollector(
		sourcecypher.WriteCountsCollectorFromContext(ctx),
		func(sourcecypher.WriteCountEntry) bool { return true },
	)
	ctx = sourcecypher.WithWriteCountsCollector(ctx, collector)
	counter, canCount := w.executor.(sourcecypher.CountedWriteExecutor)
	var rejected int64
	for _, stmt := range stmts {
		if canCount && stmt.Parameters[fenceCountedKey] == true {
			delete(stmt.Parameters, fenceCountedKey)
			n, err := counter.ExecuteCountedWrite(ctx, stmt)
			if err == nil {
				rejected += n
				continue
			}
			if !errors.Is(err, sourcecypher.ErrCountedWriteUnsupported) {
				return graphmodel.WriteStats{}, sourcecypher.WrapRetryableNeo4jError(err)
			}
			canCount = false
		}
		delete(stmt.Parameters, fenceCountedKey)
		if err := w.executor.Execute(ctx, stmt); err != nil {
			return graphmodel.WriteStats{}, sourcecypher.WrapRetryableNeo4jError(err)
		}
	}
	stats := collectStats(collector)
	stats.FenceRejected = int(rejected)
	return stats, nil
}

// fenceCountedKey marks, inside the writer only, a statement that returns
// the fence-rejected count. It is removed before the statement executes, so
// it never reaches the graph.
const fenceCountedKey = "_supply_chain_fence_counted"

func (w *Writer) statements(write graphmodel.Write) ([]sourcecypher.Statement, error) {
	nodesByLabel := map[string][]graphmodel.Node{}
	for _, node := range write.Nodes {
		spec, ok := specFor(node.Label)
		if !ok || spec.family != write.Family {
			return nil, fmt.Errorf("supply-chain graph node label %q is not in family %q", node.Label, write.Family)
		}
		if strings.TrimSpace(node.ID) == "" {
			return nil, fmt.Errorf("supply-chain graph %s node id is required", node.Label)
		}
		for key := range node.Properties {
			if _, declared := spec.properties[key]; !declared {
				return nil, fmt.Errorf("supply-chain graph %s property %q is not declared", node.Label, key)
			}
		}
		for _, edge := range node.Edges {
			if err := validateEdge(spec, edge); err != nil {
				return nil, err
			}
		}
		nodesByLabel[node.Label] = append(nodesByLabel[node.Label], node)
	}
	deletionsByLabel := map[string][]graphmodel.Deletion{}
	for _, del := range write.Deletions {
		spec, ok := specFor(del.Label)
		if !ok || spec.family != write.Family || strings.TrimSpace(del.ID) == "" {
			return nil, fmt.Errorf("supply-chain graph deletion %s/%q is not valid for family %q", del.Label, del.ID, write.Family)
		}
		deletionsByLabel[del.Label] = append(deletionsByLabel[del.Label], del)
	}

	var stmts []sourcecypher.Statement
	for _, spec := range labelSpecs {
		nodes := nodesByLabel[spec.label]
		if len(nodes) == 0 {
			continue
		}
		sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })
		rows, err := nodeRows(write, nodes)
		if err != nil {
			return nil, err
		}
		if spec.label == graphmodel.LabelSBOMDocument {
			retractRows := componentRetractRows(write, nodes)
			stmts = append(stmts, w.batch(ComponentRetractCypher, retractRows, spec.label, "component_retract ContainerImage")...)
			stmts = append(stmts, w.batch(ComponentIndexRetractCypher, retractRows, spec.label, "component_retract ContainerImageIndex")...)
		}
		stmts = append(stmts, w.batch(render(NodeCreateCypherTemplate, spec.label), rows, spec.label, "node_create")...)
		stmts = append(stmts, fenceCounted(w.batch(render(NodeUpdateCypherTemplate, spec.label), rows, spec.label, "node_update"))...)
		for _, edge := range spec.edges {
			edgeRowSet := edgeRows(write, nodes, edge)
			targets := imageTargets(edge.targetLabel)
			for _, target := range targets {
				step := "edge_merge " + edge.rel
				if len(targets) > 1 {
					step += " " + target
				}
				stmts = append(stmts, w.batch(renderEdgeMerge(spec.label, edge, target), edgeRowSet, spec.label, step)...)
			}
		}
		if spec.label == graphmodel.LabelSBOMDocument {
			pkgRows, versionRows := componentRows(write, nodes)
			stmts = append(stmts, w.batch(ComponentPackageMergeCypher, pkgRows, spec.label, "component_merge Package ContainerImage")...)
			stmts = append(stmts, w.batch(ComponentIndexPackageMergeCypher, pkgRows, spec.label, "component_merge Package ContainerImageIndex")...)
			stmts = append(stmts, w.batch(ComponentVersionMergeCypher, versionRows, spec.label, "component_merge PackageVersion ContainerImage")...)
			stmts = append(stmts, w.batch(ComponentIndexVersionMergeCypher, versionRows, spec.label, "component_merge PackageVersion ContainerImageIndex")...)
		}
		stmts = append(stmts, w.batch(renderEdgeRetract(spec), keepRows(write, nodes), spec.label, "edge_retract")...)
	}
	for _, spec := range labelSpecs {
		dels := deletionsByLabel[spec.label]
		if len(dels) == 0 {
			continue
		}
		sort.Slice(dels, func(i, j int) bool { return dels[i].ID < dels[j].ID })
		rows := make([]map[string]any, 0, len(dels))
		for _, del := range dels {
			rows = append(rows, map[string]any{
				"id": del.ID, "generation_id": fenceGeneration(del.Fence, write),
				"fencing_token": del.Fence.Token, "observed_at_ns": del.Fence.ObservedAt.UnixNano(),
			})
		}
		if spec.label == graphmodel.LabelSBOMDocument {
			stmts = append(stmts, w.batch(ComponentDeleteCypher, rows, spec.label, "component_delete ContainerImage")...)
			stmts = append(stmts, w.batch(ComponentIndexDeleteCypher, rows, spec.label, "component_delete ContainerImageIndex")...)
		}
		stmts = append(stmts, fenceCounted(w.batch(render(NodeDeleteCypherTemplate, spec.label), rows, spec.label, "node_delete"))...)
	}
	return stmts, nil
}

func validateEdge(spec labelSpec, edge graphmodel.Edge) error {
	if strings.TrimSpace(edge.TargetKey) == "" {
		return fmt.Errorf("supply-chain graph %s %s edge target key is required", spec.label, edge.Type)
	}
	if edge.Type == graphmodel.RelContainsComponent {
		if spec.label != graphmodel.LabelSBOMDocument || strings.TrimSpace(edge.ViaDigest) == "" ||
			(edge.TargetLabel != graphmodel.AnchorPackage && edge.TargetLabel != graphmodel.AnchorPackageVersion) ||
			(edge.TargetLabel == graphmodel.AnchorPackageVersion && strings.TrimSpace(edge.TargetVersion) == "") {
			return fmt.Errorf("supply-chain graph %s CONTAINS_COMPONENT edge is malformed", spec.label)
		}
		return nil
	}
	if _, ok := spec.edge(edge.Type, edge.TargetLabel); !ok {
		return fmt.Errorf("supply-chain graph %s does not own %s edges to %s", spec.label, edge.Type, edge.TargetLabel)
	}
	return nil
}

// batch splits rows into UNWIND statements tagged with this writer's
// statement metadata. No rows means no statement.
func (w *Writer) batch(cypher string, rows []map[string]any, label, step string) []sourcecypher.Statement {
	if len(rows) == 0 {
		return nil
	}
	operation := sourcecypher.OperationCanonicalUpsert
	if strings.Contains(step, "retract") || strings.Contains(step, "delete") {
		operation = sourcecypher.OperationCanonicalRetract
	}
	stmts := sourcecypher.BuildBatchedStatements(cypher, rows, w.batchSize)
	for index := range stmts {
		stmts[index].Operation = operation
		stmts[index].Parameters[sourcecypher.StatementMetadataPhaseKey] = Phase
		stmts[index].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = label
		stmts[index].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
			"label=%s rows=%d %s", label, len(stmts[index].Parameters["rows"].([]map[string]any)), step,
		)
	}
	return stmts
}

// fenceCounted marks stmts as returning the fence-rejected count.
func fenceCounted(stmts []sourcecypher.Statement) []sourcecypher.Statement {
	for i := range stmts {
		stmts[i].Parameters[fenceCountedKey] = true
	}
	return stmts
}

// fenceGeneration is the generation a fence belongs to: its own, or the
// write's when the builder left it empty.
func fenceGeneration(f graphmodel.Fence, write graphmodel.Write) string {
	if f.GenerationID != "" {
		return f.GenerationID
	}
	return write.GenerationID
}

// fenceFields binds the fence every fenced statement compares: id,
// generation_id, fencing_token, and observed_at_ns.
func fenceFields(row map[string]any, node graphmodel.Node, write graphmodel.Write) map[string]any {
	row["id"] = node.ID
	row["generation_id"] = fenceGeneration(node.Fence, write)
	row["fencing_token"] = node.Fence.Token
	row["observed_at_ns"] = node.Fence.ObservedAt.UnixNano()
	row["scope_id"] = write.ScopeID
	row["evidence_source"] = write.EvidenceSource()
	return row
}

func nodeRows(write graphmodel.Write, nodes []graphmodel.Node) ([]map[string]any, error) {
	rows := make([]map[string]any, 0, len(nodes))
	for _, node := range nodes {
		props := make(map[string]any, len(node.Properties))
		for key, value := range node.Properties {
			props[key] = value
		}
		row := fenceFields(map[string]any{"props": props}, node, write)
		hash, err := contentHash(row)
		if err != nil {
			return nil, fmt.Errorf("hash supply-chain graph %s node %q: %w", node.Label, node.ID, err)
		}
		row["content_hash"] = hash
		rows = append(rows, row)
	}
	return rows, nil
}

// contentHash is a sha256 over the row's JSON encoding; encoding/json sorts
// map keys, so equal rows hash equally.
func contentHash(row map[string]any) (string, error) {
	encoded, err := json.Marshal(row)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}

func edgeRows(write graphmodel.Write, nodes []graphmodel.Node, spec edgeSpec) []map[string]any {
	var rows []map[string]any
	for _, node := range nodes {
		for _, edge := range node.Edges {
			if edge.Type == spec.rel && edge.TargetLabel == spec.targetLabel {
				rows = append(rows, fenceFields(map[string]any{"target_key": edge.TargetKey}, node, write))
			}
		}
	}
	return rows
}

func componentRows(write graphmodel.Write, nodes []graphmodel.Node) ([]map[string]any, []map[string]any) {
	var pkgRows, versionRows []map[string]any
	for _, node := range nodes {
		for _, edge := range node.Edges {
			if edge.Type != graphmodel.RelContainsComponent {
				continue
			}
			row := fenceFields(map[string]any{"target_key": edge.TargetKey, "via_digest": edge.ViaDigest}, node, write)
			if edge.TargetLabel == graphmodel.AnchorPackageVersion {
				row["target_version"] = edge.TargetVersion
				versionRows = append(versionRows, row)
				continue
			}
			pkgRows = append(pkgRows, row)
		}
	}
	return pkgRows, versionRows
}

// componentRetractRows carries each document's new subject digest and the
// composite keep keys digest|Package|uid or digest|PackageVersion|id|version,
// the same keys ComponentRetractCypher derives from the stored edges.
func componentRetractRows(write graphmodel.Write, nodes []graphmodel.Node) []map[string]any {
	rows := make([]map[string]any, 0, len(nodes))
	for _, node := range nodes {
		keep := []string{}
		for _, edge := range node.Edges {
			if edge.Type != graphmodel.RelContainsComponent {
				continue
			}
			key := edge.ViaDigest + "|" + edge.TargetLabel + "|" + edge.TargetKey
			if edge.TargetLabel == graphmodel.AnchorPackageVersion {
				key += "|" + edge.TargetVersion
			}
			keep = append(keep, key)
		}
		sort.Strings(keep)
		row := fenceFields(map[string]any{
			"subject_digest": node.Properties["subject_digest"], "components_complete": node.ComponentsComplete, "keep": keep,
		}, node, write)
		rows = append(rows, row)
	}
	return rows
}

// keepRows lists every node with its owned-edge keys type|anchor-identity,
// excluding CONTAINS_COMPONENT, which ComponentRetractCypher owns. A node
// with no desired edge keeps nothing, so all its owned edges retract.
func keepRows(write graphmodel.Write, nodes []graphmodel.Node) []map[string]any {
	rows := make([]map[string]any, 0, len(nodes))
	for _, node := range nodes {
		keep := []string{}
		for _, edge := range node.Edges {
			if edge.Type != graphmodel.RelContainsComponent {
				keep = append(keep, edge.Type+"|"+edge.TargetKey)
			}
		}
		sort.Strings(keep)
		rows = append(rows, map[string]any{
			"id": node.ID, "generation_id": fenceGeneration(node.Fence, write), "fencing_token": node.Fence.Token,
			"observed_at_ns": node.Fence.ObservedAt.UnixNano(), "keep": keep,
		})
	}
	return rows
}

func collectStats(collector *sourcecypher.WriteCountsCollector) graphmodel.WriteStats {
	stats := graphmodel.WriteStats{}
	if collector == nil {
		return stats
	}
	for _, entry := range collector.Entries() {
		stats.NodesCreated += int(entry.Counters.NodesCreated)
		stats.NodesDeleted += int(entry.Counters.NodesDeleted)
		stats.EdgesCreated += int(entry.Counters.RelationshipsCreated)
		stats.EdgesDeleted += int(entry.Counters.RelationshipsDeleted)
		stats.PropertiesSet += int(entry.Counters.PropertiesSet)
	}
	return stats
}
