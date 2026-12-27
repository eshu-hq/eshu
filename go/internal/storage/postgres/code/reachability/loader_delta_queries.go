// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reachabilitystore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type deltaGenerationMeta struct {
	generationID            string
	status                  string
	isDelta                 bool
	sourceCommitSHA         string
	deltaBaselineCommitSHA  string
	deltaUnionBaseCommitSHA string
	deltaIncremental        bool
	activatedAt             sql.NullTime
	stillActive             bool
}

type deltaChainLink struct {
	generationID    string
	status          string
	isDelta         bool
	sourceCommitSHA string
	activatedAt     time.Time
	sourceRunID     string
}

func loadDeltaTargetGeneration(
	ctx context.Context,
	queryer db.Queryer,
	scopeID, generationID string,
) (deltaGenerationMeta, bool, error) {
	rows, err := queryer.QueryContext(ctx, deltaReachabilityTargetGenerationSQL, scopeID, generationID)
	if err != nil {
		return deltaGenerationMeta{}, false, fmt.Errorf("query delta target generation: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var meta deltaGenerationMeta
	found := false
	if rows.Next() {
		found = true
		if err := rows.Scan(
			&meta.generationID,
			&meta.status,
			&meta.isDelta,
			&meta.sourceCommitSHA,
			&meta.deltaBaselineCommitSHA,
			&meta.deltaUnionBaseCommitSHA,
			&meta.deltaIncremental,
			&meta.activatedAt,
			&meta.stillActive,
		); err != nil {
			return deltaGenerationMeta{}, false, fmt.Errorf("scan delta target generation: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return deltaGenerationMeta{}, false, err
	}
	return meta, found, nil
}

func loadSingleDeltaChainLink(
	ctx context.Context,
	queryer db.Queryer,
	query string,
	args ...any,
) (deltaChainLink, bool, error) {
	links, err := loadDeltaChainLinks(ctx, queryer, query, args...)
	if err != nil {
		return deltaChainLink{}, false, err
	}
	if len(links) == 0 {
		return deltaChainLink{}, false, nil
	}
	return links[0], true, nil
}

func loadDeltaChainLinks(
	ctx context.Context,
	queryer db.Queryer,
	query string,
	args ...any,
) ([]deltaChainLink, error) {
	rows, err := queryer.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query delta reachability chain: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var links []deltaChainLink
	for rows.Next() {
		var link deltaChainLink
		if err := rows.Scan(
			&link.generationID,
			&link.status,
			&link.isDelta,
			&link.sourceCommitSHA,
			&link.activatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan delta reachability chain link: %w", err)
		}
		links = append(links, link)
	}
	return links, rows.Err()
}

func verifyDeltaBaseFullRun(
	ctx context.Context,
	queryer db.Queryer,
	scopeID, repositoryID, baseGenerationID string,
) (string, bool, error) {
	rows, err := queryer.QueryContext(ctx, deltaReachabilityVerifyBaseFullRunSQL, scopeID, repositoryID, baseGenerationID)
	if err != nil {
		return "", false, fmt.Errorf("verify delta base full run: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var runID string
	found := false
	if rows.Next() {
		found = true
		if err := rows.Scan(&runID); err != nil {
			return "", false, fmt.Errorf("scan delta base full run: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return "", false, err
	}
	return strings.TrimSpace(runID), found && strings.TrimSpace(runID) != "", nil
}

func verifyDeltaIntermediateRuns(
	ctx context.Context,
	queryer db.Queryer,
	scopeID, repositoryID string,
	generationIDs []string,
) (map[string]string, error) {
	rows, err := queryer.QueryContext(ctx, deltaReachabilityVerifyIntermediateRunsSQL, scopeID, repositoryID, generationIDs)
	if err != nil {
		return nil, fmt.Errorf("verify intermediate delta runs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	runByGen := make(map[string]string, len(generationIDs))
	for rows.Next() {
		var genID, runID string
		if err := rows.Scan(&genID, &runID); err != nil {
			return nil, fmt.Errorf("scan intermediate delta run: %w", err)
		}
		if _, exists := runByGen[genID]; !exists {
			runByGen[genID] = strings.TrimSpace(runID)
		}
	}
	return runByGen, rows.Err()
}

func deltaChainLinksPruned(
	ctx context.Context,
	queryer db.Queryer,
	scopeID string,
	supersededGenerationIDs []string,
) (bool, error) {
	scopeHash := deltaRetentionHashID("scope", scopeID)
	genHashes := make([]string, len(supersededGenerationIDs))
	for i, genID := range supersededGenerationIDs {
		genHashes[i] = deltaRetentionHashID("generation", genID)
	}
	rows, err := queryer.QueryContext(ctx, deltaReachabilityRetentionPrunedSQL, scopeHash, genHashes)
	if err != nil {
		return false, fmt.Errorf("probe delta lineage retention events: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var pruned bool
	if rows.Next() {
		if err := rows.Scan(&pruned); err != nil {
			return false, fmt.Errorf("scan delta lineage retention probe: %w", err)
		}
	}
	return pruned, rows.Err()
}

// deltaRetentionHashID mirrors postgres.retentionHashID without importing the
// parent postgres package (#6693 leaf-import invariant).
func deltaRetentionHashID(kind, value string) string {
	sum := sha256.Sum256([]byte(kind + "\x00" + value))
	return hex.EncodeToString(sum[:])
}

func loadDeltaRepositoryFacts(
	ctx context.Context,
	queryer db.Queryer,
	scopeID string,
	generationIDs []string,
) (map[string][]facts.Envelope, error) {
	rows, err := queryer.QueryContext(ctx, deltaReachabilityRepositoryFactsSQL, scopeID, generationIDs)
	if err != nil {
		return nil, fmt.Errorf("query delta repository facts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	byGen := make(map[string][]facts.Envelope, len(generationIDs))
	for rows.Next() {
		var genID, factKind string
		var rawPayload []byte
		if err := rows.Scan(&genID, &factKind, &rawPayload); err != nil {
			return nil, fmt.Errorf("scan delta repository fact: %w", err)
		}
		var payload map[string]any
		if len(rawPayload) > 0 {
			if err := json.Unmarshal(rawPayload, &payload); err != nil {
				return nil, fmt.Errorf("decode delta repository fact payload: %w", err)
			}
		}
		byGen[genID] = append(byGen[genID], facts.Envelope{
			FactKind: factKind,
			Payload:  payload,
		})
	}
	return byGen, rows.Err()
}

func loadDeltaChainEdges(
	ctx context.Context,
	queryer db.Queryer,
	scopeID, repositoryID string,
	generationIDs, sourceRunIDs []string,
) (map[string][]deltaReachabilityEdge, error) {
	rows, err := queryer.QueryContext(ctx, deltaReachabilityChainEdgesSQL, scopeID, repositoryID, generationIDs, sourceRunIDs)
	if err != nil {
		return nil, fmt.Errorf("query delta chain edges: %w", err)
	}
	defer func() { _ = rows.Close() }()
	byGen := make(map[string][]deltaReachabilityEdge, len(generationIDs))
	for rows.Next() {
		var genID string
		var edge deltaReachabilityEdge
		if err := rows.Scan(
			&genID,
			&edge.sourceEntityID,
			&edge.targetEntityID,
			&edge.relationshipType,
			&edge.resolutionMethod,
			&edge.sourceFile,
			&edge.calleeFile,
			&edge.calleeSymbol,
			&edge.calleeEntityType,
			&edge.fullName,
			&edge.calleeRepoID,
		); err != nil {
			return nil, fmt.Errorf("scan delta chain edge: %w", err)
		}
		edge.relationshipType = strings.ToUpper(strings.TrimSpace(edge.relationshipType))
		edge.resolutionMethod = strings.TrimSpace(edge.resolutionMethod)
		edge.calleeSymbol = strings.TrimSpace(edge.calleeSymbol)
		edge.calleeEntityType = strings.TrimSpace(edge.calleeEntityType)
		edge.fullName = strings.TrimSpace(edge.fullName)
		edge.calleeRepoID = strings.TrimSpace(edge.calleeRepoID)
		byGen[genID] = append(byGen[genID], edge)
	}
	return byGen, rows.Err()
}

func loadLiveEntityIDs(
	ctx context.Context,
	queryer db.Queryer,
	entityIDs []string,
) (map[string]struct{}, error) {
	live := make(map[string]struct{}, len(entityIDs))
	if len(entityIDs) == 0 {
		return live, nil
	}
	rows, err := queryer.QueryContext(ctx, deltaReachabilityLiveEntityIDsSQL, entityIDs)
	if err != nil {
		return nil, fmt.Errorf("query live reachability entities: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var entityID string
		if err := rows.Scan(&entityID); err != nil {
			return nil, fmt.Errorf("scan live reachability entity: %w", err)
		}
		live[entityID] = struct{}{}
	}
	return live, rows.Err()
}

func loadModifiedFileEntities(
	ctx context.Context,
	queryer db.Queryer,
	repositoryID string,
	modifiedPaths []string,
	repoRoots []string,
) ([]deltaLiveEntity, error) {
	rows, err := queryer.QueryContext(ctx, deltaReachabilityModifiedFileEntitiesSQL, repositoryID, modifiedPaths)
	if err != nil {
		return nil, fmt.Errorf("query modified-file live entities: %w", err)
	}
	defer func() { _ = rows.Close() }()
	entities := make([]deltaLiveEntity, 0)
	for rows.Next() {
		var entity deltaLiveEntity
		if err := rows.Scan(
			&entity.entityID,
			&entity.relativePath,
			&entity.entityName,
			&entity.entityType,
			&entity.scipSymbol,
		); err != nil {
			return nil, fmt.Errorf("scan modified-file live entity: %w", err)
		}
		entity.relativePath = normalizeRepoRelativePath(entity.relativePath, repoRoots...)
		entity.entityName = strings.TrimSpace(entity.entityName)
		entity.entityType = strings.TrimSpace(entity.entityType)
		entity.scipSymbol = strings.TrimSpace(entity.scipSymbol)
		entities = append(entities, entity)
	}
	return entities, rows.Err()
}
