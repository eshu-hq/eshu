// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
)

// DefaultPacksRelDir is the canonical repo-relative directory holding shipped
// first-party correlation-pack/v1 YAML packs.
const DefaultPacksRelDir = "go/internal/correlation/pack/bundled"

// DefaultPacksDir returns the canonical first-party bundled pack directory
// under repoRoot.
func DefaultPacksDir(repoRoot string) string {
	return filepath.Join(repoRoot, filepath.FromSlash(DefaultPacksRelDir))
}

// DiscoveredPack is one decoded correlation-pack/v1 document together with its
// repo-relative slash path.
type DiscoveredPack struct {
	RelPath string
	AbsPath string
	Pack    pack.Pack
}

// DiscoverPacks recursively scans packsDir for .yaml, .yml, and .json
// correlation-pack/v1 files, strictly decodes each via pack.Decode, and rejects
// duplicate metadata.name values. The root manifest.yaml sidecar (the
// rule-pack manifest) is skipped; nested files of that name are still packs. When packsDir is empty it defaults to
// DefaultPacksDir(repoRoot) and tolerates a missing default directory; an
// explicitly supplied non-existent packsDir fails closed.
func DiscoverPacks(repoRoot, packsDir string) ([]DiscoveredPack, error) {
	explicit := strings.TrimSpace(packsDir) != ""
	dir := strings.TrimSpace(packsDir)
	if !explicit {
		dir = DefaultPacksDir(repoRoot)
	}
	info, err := os.Stat(dir)
	if err != nil {
		if !explicit && os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("packcontract: stat packs dir %s: %w", dir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("packcontract: packs path %s is not a directory", dir)
	}

	var paths []string
	walkErr := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == "vendor" || entry.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if path == filepath.Join(dir, "manifest.yaml") {
			// The rule-pack manifest sidecar is wiring, not a pack document.
			return nil
		}
		ext := strings.ToLower(filepath.Ext(entry.Name()))
		if ext == ".yaml" || ext == ".yml" || ext == ".json" {
			paths = append(paths, path)
		}
		return nil
	})
	if walkErr != nil {
		return nil, fmt.Errorf("packcontract: walk packs dir %s: %w", dir, walkErr)
	}
	sort.Strings(paths)

	out := make([]DiscoveredPack, 0, len(paths))
	seenNames := make(map[string]string, len(paths))
	for _, abs := range paths {
		rel, relErr := filepath.Rel(repoRoot, abs)
		if relErr != nil || strings.HasPrefix(rel, "..") {
			rel = abs
		}
		rel = filepath.ToSlash(rel)

		raw, readErr := os.ReadFile(abs) // #nosec G304 -- path discovered under configured packsDir.
		if readErr != nil {
			return nil, fmt.Errorf("packcontract: read %s: %w", rel, readErr)
		}
		decoded, decErr := pack.Decode(raw)
		if decErr != nil {
			return nil, fmt.Errorf("packcontract: decode %s: %w", rel, decErr)
		}
		if prev, dup := seenNames[decoded.Metadata.Name]; dup {
			return nil, fmt.Errorf("packcontract: duplicate pack metadata.name %q in %s and %s", decoded.Metadata.Name, prev, rel)
		}
		seenNames[decoded.Metadata.Name] = rel
		out = append(out, DiscoveredPack{
			RelPath: rel,
			AbsPath: abs,
			Pack:    decoded,
		})
	}
	return out, nil
}

// RetractableSurfaces extracts the sorted, deduplicated graph node labels
// (from node outputs) and graph edge types (from edge outputs) emitted across
// packs. Findings and node_properties do not create new graph nodes or edges
// and are excluded.
func RetractableSurfaces(packs []DiscoveredPack) (nodeLabels []string, edgeTypes []string) {
	nodeSet := map[string]struct{}{}
	edgeSet := map[string]struct{}{}
	for _, dp := range packs {
		for _, out := range dp.Pack.Outputs {
			switch out.Kind {
			case pack.OutputNode:
				if out.Label != "" {
					nodeSet[out.Label] = struct{}{}
				}
			case pack.OutputEdge:
				if out.Label != "" {
					edgeSet[out.Label] = struct{}{}
				}
			case pack.OutputNodeProperties, pack.OutputFinding:
				// Properties updates and findings do not create new retractable
				// graph node labels or edge types.
			}
		}
	}
	nodeLabels = make([]string, 0, len(nodeSet))
	for label := range nodeSet {
		nodeLabels = append(nodeLabels, label)
	}
	slices.Sort(nodeLabels)

	edgeTypes = make([]string, 0, len(edgeSet))
	for edgeType := range edgeSet {
		edgeTypes = append(edgeTypes, edgeType)
	}
	slices.Sort(edgeTypes)
	return nodeLabels, edgeTypes
}
