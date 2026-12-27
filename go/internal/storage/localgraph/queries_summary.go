// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"sort"
	"strings"
)

const (
	defaultHubsLimit     = 20
	maxHubsLimit         = 200
	defaultClustersLimit = 15
	maxClustersLimit     = 200
	maxTopSymbolsPerMod  = 5
)

// TopHubs returns the highest fan-in symbols in the worktree for get_repo_map.
func (s *Store) TopHubs(ctx context.Context, limit int) ([]HubRecord, error) {
	worktreeID, err := s.requireWorktreeID(ctx)
	if err != nil {
		return nil, err
	}
	rowLimit := clampPositive(limit, defaultHubsLimit, maxHubsLimit)

	const querySQL = `
		WITH in_deg AS (
			SELECT target_uid AS uid, COUNT(*) AS cnt
			FROM edges
			WHERE worktree_id = ? AND edge_kind IN ('CALLS', 'REFERENCES', 'INHERITS')
			GROUP BY target_uid
		),
		out_deg AS (
			SELECT source_uid AS uid, COUNT(*) AS cnt
			FROM edges
			WHERE worktree_id = ? AND edge_kind IN ('CALLS', 'REFERENCES', 'INHERITS')
			GROUP BY source_uid
		)
		SELECT n.uid, n.path, n.name, n.qualified, n.kind, n.language, n.extractor,
		       n.exported, n.is_test, n.start_line, n.end_line, n.signature,
		       n.receiver, n.module_path, n.content_hash,
		       COALESCE(i.cnt, 0) AS in_count,
		       COALESCE(o.cnt, 0) AS out_count
		FROM nodes n
		LEFT JOIN in_deg i ON i.uid = n.uid
		LEFT JOIN out_deg o ON o.uid = n.uid
		WHERE n.worktree_id = ? AND n.is_test = 0
		ORDER BY in_count DESC, out_count DESC, n.exported DESC, n.path ASC, n.start_line ASC
		LIMIT ?`

	rows, err := s.reader.QueryContext(ctx, querySQL, worktreeID, worktreeID, worktreeID, rowLimit)
	if err != nil {
		return nil, s.wrapDBErr("query top hubs", err)
	}
	defer func() {
		_ = rows.Close()
	}()

	var hubs []HubRecord
	for rows.Next() {
		var h HubRecord
		var exported, isTest int
		if scanErr := rows.Scan(
			&h.Symbol.UID, &h.Symbol.Path, &h.Symbol.Name, &h.Symbol.Qualified,
			&h.Symbol.Kind, &h.Symbol.Language, &h.Symbol.Extractor,
			&exported, &isTest, &h.Symbol.StartLine, &h.Symbol.EndLine,
			&h.Symbol.Signature, &h.Symbol.Receiver, &h.Symbol.ModulePath, &h.Symbol.ContentHash,
			&h.InDegree, &h.OutCount,
		); scanErr != nil {
			return nil, s.wrapDBErr("scan top hub", scanErr)
		}
		h.Symbol.Exported = exported != 0
		h.Symbol.IsTest = isTest != 0
		hubs = append(hubs, h)
	}
	if err := rows.Err(); err != nil {
		return nil, s.wrapDBErr("iterate top hubs", err)
	}
	return hubs, nil
}

// ModuleClusters summarizes cohesive directories/modules with file counts,
// symbol counts, top exported symbols, inter-module imports, and incoming refs.
func (s *Store) ModuleClusters(ctx context.Context, limit int) ([]ModuleCluster, error) {
	worktreeID, err := s.requireWorktreeID(ctx)
	if err != nil {
		return nil, err
	}
	rowLimit := clampPositive(limit, defaultClustersLimit, maxClustersLimit)

	clustersByMod, err := s.aggregateModuleFilesAndNodes(ctx, worktreeID)
	if err != nil {
		return nil, err
	}
	if len(clustersByMod) == 0 {
		return nil, nil
	}

	if err := s.populateModuleImportsAndRefs(ctx, worktreeID, clustersByMod); err != nil {
		return nil, err
	}

	clusters := make([]ModuleCluster, 0, len(clustersByMod))
	for _, c := range clustersByMod {
		sort.Strings(c.Languages)
		sort.Strings(c.ImportsOut)
		clusters = append(clusters, *c)
	}

	sort.Slice(clusters, func(i, j int) bool {
		if clusters[i].IncomingRefs != clusters[j].IncomingRefs {
			return clusters[i].IncomingRefs > clusters[j].IncomingRefs
		}
		if clusters[i].SymbolCount != clusters[j].SymbolCount {
			return clusters[i].SymbolCount > clusters[j].SymbolCount
		}
		return clusters[i].ModulePath < clusters[j].ModulePath
	})

	if len(clusters) > rowLimit {
		clusters = clusters[:rowLimit]
	}
	return clusters, nil
}

func (s *Store) aggregateModuleFilesAndNodes(
	ctx context.Context,
	worktreeID string,
) (map[string]*ModuleCluster, error) {
	clusters := make(map[string]*ModuleCluster)
	langSets := make(map[string]map[string]struct{})

	rows, err := s.reader.QueryContext(ctx, `SELECT path, language FROM files WHERE worktree_id = ?`, worktreeID)
	if err != nil {
		return nil, s.wrapDBErr("query module files", err)
	}
	defer func() {
		_ = rows.Close()
	}()

	for rows.Next() {
		var relPath, lang string
		if scanErr := rows.Scan(&relPath, &lang); scanErr != nil {
			return nil, s.wrapDBErr("scan module file", scanErr)
		}
		mod := relativeModulePath(relPath)
		c, ok := clusters[mod]
		if !ok {
			c = &ModuleCluster{ModulePath: mod}
			clusters[mod] = c
			langSets[mod] = make(map[string]struct{})
		}
		c.FileCount++
		langSets[mod][lang] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, s.wrapDBErr("iterate module files", err)
	}

	for mod, langs := range langSets {
		clusters[mod].Languages = sortedMapKeys(langs)
	}

	if err := s.populateModuleTopSymbols(ctx, worktreeID, clusters); err != nil {
		return nil, err
	}
	return clusters, nil
}

func (s *Store) populateModuleTopSymbols(
	ctx context.Context,
	worktreeID string,
	clusters map[string]*ModuleCluster,
) error {
	rows, err := s.reader.QueryContext(
		ctx,
		`SELECT module_path, name, exported, is_test
		 FROM nodes
		 WHERE worktree_id = ?
		 ORDER BY module_path ASC, exported DESC, is_test ASC, start_line ASC, name ASC`,
		worktreeID,
	)
	if err != nil {
		return s.wrapDBErr("query module symbols", err)
	}
	defer func() {
		_ = rows.Close()
	}()

	seenTop := make(map[string]map[string]struct{})
	for rows.Next() {
		var mod, name string
		var exported, isTest int
		if scanErr := rows.Scan(&mod, &name, &exported, &isTest); scanErr != nil {
			return s.wrapDBErr("scan module symbol", scanErr)
		}
		c, ok := clusters[mod]
		if !ok {
			continue
		}
		c.SymbolCount++
		if isTest != 0 || len(c.TopSymbols) >= maxTopSymbolsPerMod {
			continue
		}
		if seenTop[mod] == nil {
			seenTop[mod] = make(map[string]struct{})
		}
		if _, dup := seenTop[mod][name]; dup {
			continue
		}
		seenTop[mod][name] = struct{}{}
		c.TopSymbols = append(c.TopSymbols, name)
	}
	if err := rows.Err(); err != nil {
		return s.wrapDBErr("iterate module symbols", err)
	}
	return nil
}

func (s *Store) populateModuleImportsAndRefs(
	ctx context.Context,
	worktreeID string,
	clusters map[string]*ModuleCluster,
) error {
	impRows, err := s.reader.QueryContext(
		ctx,
		`SELECT source_path, target_uid FROM edges WHERE worktree_id = ? AND edge_kind = 'IMPORTS'`,
		worktreeID,
	)
	if err != nil {
		return s.wrapDBErr("query module imports", err)
	}
	defer func() {
		_ = impRows.Close()
	}()

	impSets := make(map[string]map[string]struct{})
	for impRows.Next() {
		var srcPath, targetUID string
		if scanErr := impRows.Scan(&srcPath, &targetUID); scanErr != nil {
			return s.wrapDBErr("scan module import", scanErr)
		}
		srcMod := relativeModulePath(srcPath)
		targetMod := strings.TrimPrefix(targetUID, "module:")
		if targetMod == "" || targetMod == srcMod {
			continue
		}
		if impSets[srcMod] == nil {
			impSets[srcMod] = make(map[string]struct{})
		}
		impSets[srcMod][targetMod] = struct{}{}
	}
	if err := impRows.Err(); err != nil {
		return s.wrapDBErr("iterate module imports", err)
	}
	for mod, targets := range impSets {
		if c, ok := clusters[mod]; ok {
			c.ImportsOut = sortedMapKeys(targets)
		}
	}

	refRows, err := s.reader.QueryContext(
		ctx,
		`SELECT n.module_path, e.source_path
		 FROM edges e
		 JOIN nodes n ON n.worktree_id = e.worktree_id AND n.uid = e.target_uid
		 WHERE e.worktree_id = ? AND e.edge_kind IN ('CALLS', 'REFERENCES', 'INHERITS')`,
		worktreeID,
	)
	if err != nil {
		return s.wrapDBErr("query module incoming refs", err)
	}
	defer func() {
		_ = refRows.Close()
	}()

	for refRows.Next() {
		var targetMod, srcPath string
		if scanErr := refRows.Scan(&targetMod, &srcPath); scanErr != nil {
			return s.wrapDBErr("scan module incoming ref", scanErr)
		}
		if relativeModulePath(srcPath) != targetMod {
			if c, ok := clusters[targetMod]; ok {
				c.IncomingRefs++
			}
		}
	}
	if err := refRows.Err(); err != nil {
		return s.wrapDBErr("iterate module incoming refs", err)
	}
	return nil
}
