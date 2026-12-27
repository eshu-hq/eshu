// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"sync/atomic"
	"time"
)

const defaultMaxSCIPBytes = int64(128 << 20) // 128 MiB

// Typed SCIP ingestion sentinel errors (always wrapped with %w).
var (
	ErrSCIPTooLarge = errors.New("localgraph scip index exceeds max bytes")
	ErrSCIPInvalid  = errors.New("localgraph scip index invalid")
)

// SCIPImportOptions configures one pure-Go SCIP index ingestion pass.
type SCIPImportOptions struct {
	WorktreeRoot string
	IndexPath    string
	Reader       io.Reader
	MaxBytes     int64
}

// SCIPImportStats summarizes the results of one IngestSCIP call.
type SCIPImportStats struct {
	Documents        int    `json:"documents"`
	CoveredFiles     int    `json:"covered_files"`
	EdgesWritten     int    `json:"edges_written"`
	EdgesTotal       int    `json:"edges_total,omitempty"`
	UnmatchedSymbols int    `json:"unmatched_symbols"`
	DurationMS       int64  `json:"duration_ms"`
	IndexSHA256      string `json:"index_sha256"`
	ToolName         string `json:"tool_name,omitempty"`
}

type scipCounters struct {
	imports          atomic.Int64
	filesCovered     atomic.Int64
	edgesWritten     atomic.Int64
	unmatchedSymbols atomic.Int64
}

type scipNodeSpan struct {
	UID       string
	Path      string
	Name      string
	Kind      string
	StartLine int
	EndLine   int
}

type scipResolvedEdge struct {
	SourceUID  string
	TargetUID  string
	EdgeKind   string
	SourcePath string
	TargetPath string
	Line       int
}

type scipNormalizedDoc struct {
	relPath string
	doc     scipWireDocument
}

// IngestSCIP decodes a SCIP protobuf index outside SQLite transactions, matches
// definitions and references strictly to existing indexed nodes by enclosing
// line span, and atomically replaces heuristic CALLS/REFERENCES edges on
// SCIP-covered files with resolution_method = 'scip'.
func (s *Store) IngestSCIP(ctx context.Context, opts SCIPImportOptions) (SCIPImportStats, error) {
	started := time.Now()
	if err := ctx.Err(); err != nil {
		return SCIPImportStats{}, fmt.Errorf("ingest scip context cancelled: %w", err)
	}

	if root := strings.TrimSpace(opts.WorktreeRoot); root != "" {
		id, err := ResolveWorktreeIdentity(root)
		if err != nil {
			return SCIPImportStats{}, fmt.Errorf("resolve scip worktree identity: %w", err)
		}
		s.setWorktreeIdentity(id)
	}
	worktreeID, err := s.requireSCIPWorktreeID(ctx)
	if err != nil {
		return SCIPImportStats{}, err
	}

	raw, indexSHA, err := readBoundedSCIPPayload(opts)
	if err != nil {
		return SCIPImportStats{}, err
	}

	idx, err := decodeSCIPWireIndex(raw)
	if err != nil {
		return SCIPImportStats{}, fmt.Errorf("unmarshal scip index: %w: %w", ErrSCIPInvalid, err)
	}

	docs := idx.Documents
	validDocs, docPaths := normalizeSCIPDocuments(docs)

	fileHashes, nodesByPath, err := s.loadSCIPNodesForPaths(ctx, worktreeID, docPaths)
	if err != nil {
		return SCIPImportStats{}, err
	}

	coveredFiles, edges, unmatched := resolveSCIPDocuments(validDocs, fileHashes, nodesByPath)
	toolName := strings.TrimSpace(idx.ToolName)
	indexedAt := time.Now().UTC().Format(time.RFC3339)

	written, committedCovered, err := s.commitSCIPEdgesTx(
		ctx, worktreeID, coveredFiles, fileHashes, edges, indexSHA, indexedAt, toolName,
	)
	if err != nil {
		return SCIPImportStats{}, err
	}

	_, edgesTotal, err := s.countGraphTotals(ctx, worktreeID)
	if err != nil {
		return SCIPImportStats{}, err
	}

	stats := SCIPImportStats{
		Documents:        len(docs),
		CoveredFiles:     len(committedCovered),
		EdgesWritten:     written,
		EdgesTotal:       edgesTotal,
		UnmatchedSymbols: unmatched,
		DurationMS:       time.Since(started).Milliseconds(),
		IndexSHA256:      indexSHA,
		ToolName:         toolName,
	}

	s.scip.imports.Add(1)
	s.scip.filesCovered.Add(int64(stats.CoveredFiles))
	s.scip.edgesWritten.Add(int64(stats.EdgesWritten))
	s.scip.unmatchedSymbols.Add(int64(stats.UnmatchedSymbols))

	s.logger.Info(
		"localgraph.scip.ingest",
		"worktree_id", worktreeID,
		"documents", stats.Documents,
		"covered_files", stats.CoveredFiles,
		"edges_written", stats.EdgesWritten,
		"unmatched_symbols", stats.UnmatchedSymbols,
		"tool_name", stats.ToolName,
		"index_sha256", stats.IndexSHA256,
		"duration_ms", stats.DurationMS,
	)
	return stats, nil
}

func readBoundedSCIPPayload(opts SCIPImportOptions) ([]byte, string, error) {
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxSCIPBytes
	}

	reader := opts.Reader
	var closer io.Closer
	if reader == nil {
		indexPath := strings.TrimSpace(opts.IndexPath)
		if indexPath == "" {
			return nil, "", fmt.Errorf("read scip index: %w: empty index path and reader", ErrSCIPInvalid)
		}
		// #nosec G304 -- reads operator-supplied SCIP index path validated with bounded LimitReader.
		f, err := os.Open(indexPath)
		if err != nil {
			return nil, "", fmt.Errorf("open scip index %q: %w", indexPath, err)
		}
		reader = f
		closer = f
	}
	if closer != nil {
		defer func() {
			_ = closer.Close()
		}()
	}

	raw, err := io.ReadAll(io.LimitReader(reader, maxBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("read scip index: %w", err)
	}
	if int64(len(raw)) > maxBytes {
		return nil, "", fmt.Errorf("read scip index: %w: limit %d bytes", ErrSCIPTooLarge, maxBytes)
	}

	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:]), nil
}

func normalizeSCIPRelativePath(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	slashed := strings.ReplaceAll(trimmed, `\`, "/")
	if strings.HasPrefix(slashed, "/") {
		return "", false
	}
	if len(slashed) >= 2 && slashed[1] == ':' {
		return "", false
	}
	for _, seg := range strings.Split(slashed, "/") {
		if seg == ".." {
			return "", false
		}
	}
	cleaned := path.Clean(slashed)
	cleaned = strings.TrimPrefix(cleaned, "./")
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", false
	}
	return cleaned, true
}

func (s *Store) requireSCIPWorktreeID(ctx context.Context) (string, error) {
	if err := s.hydrateWorktreeMetadata(ctx); err != nil {
		return "", err
	}
	s.mu.RLock()
	id := s.worktreeID
	s.mu.RUnlock()
	if id == "" {
		return "", fmt.Errorf("localgraph store has no indexed worktree; run IndexWorktree before IngestSCIP")
	}
	return id, nil
}

func normalizeSCIPDocuments(docs []scipWireDocument) ([]scipNormalizedDoc, []string) {
	valid := make([]scipNormalizedDoc, 0, len(docs))
	pathSet := make(map[string]struct{}, len(docs))
	for _, doc := range docs {
		rel, ok := normalizeSCIPRelativePath(doc.RelativePath)
		if !ok {
			continue
		}
		valid = append(valid, scipNormalizedDoc{relPath: rel, doc: doc})
		pathSet[rel] = struct{}{}
	}
	return valid, sortedMapKeys(pathSet)
}

func resolveSCIPDocuments(
	docs []scipNormalizedDoc,
	indexedFiles map[string]string,
	nodesByPath map[string][]scipNodeSpan,
) (coveredFiles []string, edges []scipResolvedEdge, unmatched int) {
	coveredSet := make(map[string]struct{}, len(indexedFiles))
	symbolToNode := make(map[string]scipNodeSpan)

	for _, item := range docs {
		if _, ok := indexedFiles[item.relPath]; !ok {
			continue
		}
		fileNodes := nodesByPath[item.relPath]
		for _, occ := range item.doc.Occurrences {
			sym := strings.TrimSpace(occ.Symbol)
			if sym == "" || isLocalSCIPSymbol(sym) {
				continue
			}
			if occ.SymbolRoles&scipRoleDefinition == 0 {
				continue
			}
			ps := parseSCIPSymbol(sym)
			if !ps.valid {
				unmatched++
				continue
			}
			if !ps.bindable {
				continue
			}
			line, ok := scipOccurrenceLine(occ)
			if !ok {
				unmatched++
				continue
			}
			node, matched := matchSCIPDefinitionNode(fileNodes, line, ps)
			if !matched {
				unmatched++
				continue
			}
			symbolToNode[sym] = node
			coveredSet[item.relPath] = struct{}{}
		}
	}

	type edgeKey struct {
		sourceUID string
		targetUID string
		edgeKind  string
		line      int
	}
	seen := make(map[edgeKey]struct{})

	for _, item := range docs {
		if _, ok := indexedFiles[item.relPath]; !ok {
			continue
		}
		fileNodes := nodesByPath[item.relPath]
		for _, occ := range item.doc.Occurrences {
			sym := strings.TrimSpace(occ.Symbol)
			if sym == "" || isLocalSCIPSymbol(sym) {
				continue
			}
			if occ.SymbolRoles&scipRoleDefinition != 0 {
				continue
			}
			ps := parseSCIPSymbol(sym)
			if !ps.valid {
				unmatched++
				continue
			}
			if !ps.bindable {
				continue
			}
			line, ok := scipOccurrenceLine(occ)
			if !ok {
				unmatched++
				continue
			}
			targetNode, targetOK := symbolToNode[sym]
			if !targetOK {
				unmatched++
				continue
			}
			sourceNode, sourceOK := matchSCIPEnclosingSourceNode(fileNodes, line)
			if !sourceOK {
				unmatched++
				continue
			}
			if sourceNode.UID == targetNode.UID && line == targetNode.StartLine {
				continue
			}
			edgeKind := EdgeKindReferences
			if targetNode.Kind == "function" || targetNode.Kind == "method" {
				edgeKind = EdgeKindCalls
			}
			k := edgeKey{
				sourceUID: sourceNode.UID,
				targetUID: targetNode.UID,
				edgeKind:  edgeKind,
				line:      line,
			}
			if _, dup := seen[k]; dup {
				continue
			}
			seen[k] = struct{}{}
			coveredSet[item.relPath] = struct{}{}
			edges = append(edges, scipResolvedEdge{
				SourceUID:  sourceNode.UID,
				TargetUID:  targetNode.UID,
				EdgeKind:   edgeKind,
				SourcePath: item.relPath,
				TargetPath: targetNode.Path,
				Line:       line,
			})
		}
	}

	return sortedMapKeys(coveredSet), edges, unmatched
}
