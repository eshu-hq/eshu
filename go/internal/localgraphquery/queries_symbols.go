// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraphquery

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/storage/localgraph"
)

// FindSymbol executes the schema-compatible local find_symbol query.
func (s *Service) FindSymbol(
	ctx context.Context,
	req FindSymbolRequest,
) (apicontract.ResponseEnvelope, error) {
	return s.observe(ToolFindSymbol, func() (apicontract.ResponseEnvelope, bool, error) {
		return s.findSymbol(ctx, req)
	})
}

func (s *Service) findSymbol(
	ctx context.Context,
	req FindSymbolRequest,
) (apicontract.ResponseEnvelope, bool, error) {
	if s.reader == nil {
		return errorEnvelope(ToolFindSymbol, apicontract.ErrorCodeBackendUnavailable, "localgraph reader is not configured", nil), false, nil
	}
	normalized, parsedFields, errEnv := s.validateFindSymbolRequest(ctx, req)
	if errEnv != nil {
		return *errEnv, false, nil
	}

	entityTypes := mergeEntityTypes(normalized.EntityType, normalized.EntityTypes)
	items, total, err := s.reader.FindSymbols(ctx, localgraph.SymbolQuery{
		Symbol:      normalized.Symbol,
		MatchMode:   normalized.MatchMode,
		EntityTypes: entityTypes,
		Language:    strings.TrimSpace(normalized.Language),
		Limit:       normalized.Limit,
		Offset:      normalized.Offset,
	})
	if err != nil {
		env, wrapped := storeErrorEnvelope(ToolFindSymbol, "find_symbols", err)
		return env, false, wrapped
	}

	freshness, status, envErr, err := s.readFreshnessAndStatus(ctx, ToolFindSymbol)
	if err != nil {
		return envErr, false, err
	}

	var evidence extractorEvidence
	for _, item := range items {
		evidence.add(item.Extractor)
	}
	effective := evidence.effective(status.Extractors)
	basis := effective.basis(nil)

	level := apicontract.TruthLevelDerived
	if isFreshnessStaleOrUnavailable(freshness.State) {
		level = apicontract.TruthLevelFallback
	} else if s.cfg.GoASTExactProven && basis == apicontract.TruthBasisSemanticFacts && effective.allGoAST() {
		level = apicontract.TruthLevelExact
	}
	reason := describeSymbolBasis(basis, effective, level == apicontract.TruthLevelExact) + freshnessReasonSuffix(freshness)
	truth := newTruthEnvelope(ToolFindSymbol, level, basis, freshness, reason)

	nextOff, truncated := nextOffsetPtr(normalized.Offset, len(items), total)
	data := FindSymbolData{
		Store:      StoreKindSQLite,
		Symbol:     normalized.Symbol,
		MatchMode:  normalized.MatchMode,
		Items:      nonNilSymbols(items),
		Count:      len(items),
		Total:      total,
		Limit:      normalized.Limit,
		Offset:     normalized.Offset,
		Truncated:  truncated,
		NextOffset: nextOff,
	}
	projected, err := projectDataList(data, "items", parsedFields)
	if err != nil {
		env, wrapped := storeErrorEnvelope(ToolFindSymbol, "project_fields", err)
		return env, false, wrapped
	}
	return apicontract.ResponseEnvelope{Data: projected, Truth: truth}, false, nil
}

func (s *Service) validateFindSymbolRequest(
	ctx context.Context,
	req FindSymbolRequest,
) (FindSymbolRequest, [][]string, *apicontract.ResponseEnvelope) {
	req.Symbol = strings.TrimSpace(req.Symbol)
	if req.Symbol == "" {
		env := errorEnvelope(ToolFindSymbol, apicontract.ErrorCodeInvalidArgument, "symbol is required", nil)
		return req, nil, &env
	}
	req.MatchMode = strings.TrimSpace(req.MatchMode)
	if req.MatchMode == "" {
		req.MatchMode = "exact"
	}
	if req.MatchMode != "exact" && req.MatchMode != "fuzzy" {
		env := errorEnvelope(ToolFindSymbol, apicontract.ErrorCodeInvalidArgument, "match_mode must be 'exact' or 'fuzzy'", nil)
		return req, nil, &env
	}
	if req.Limit == 0 {
		req.Limit = DefaultFindSymbolLimit
	}
	if req.Limit < 1 || req.Limit > MaxFindSymbolLimit {
		env := errorEnvelope(
			ToolFindSymbol,
			apicontract.ErrorCodeInvalidArgument,
			fmt.Sprintf("limit must be between 1 and %d", MaxFindSymbolLimit),
			nil,
		)
		return req, nil, &env
	}
	if req.Offset < 0 || req.Offset > MaxStandardOffset {
		env := errorEnvelope(
			ToolFindSymbol,
			apicontract.ErrorCodeInvalidArgument,
			fmt.Sprintf("offset must be between 0 and %d", MaxStandardOffset),
			nil,
		)
		return req, nil, &env
	}
	parsedFields, err := validateAndParseFields(req.Fields)
	if err != nil {
		env := errorEnvelope(ToolFindSymbol, apicontract.ErrorCodeInvalidArgument, err.Error(), nil)
		return req, nil, &env
	}
	if envErr := s.validateRepoID(ctx, ToolFindSymbol, req.RepoID); envErr != nil {
		return req, nil, envErr
	}
	return req, parsedFields, nil
}

// GetCallers returns bounded upstream callers for a symbol or entity_id.
func (s *Service) GetCallers(
	ctx context.Context,
	req TraversalRequest,
) (apicontract.ResponseEnvelope, error) {
	return s.observe(ToolGetCallers, func() (apicontract.ResponseEnvelope, bool, error) {
		return s.runTraversal(ctx, ToolGetCallers, "callers", req)
	})
}

// GetCallees returns bounded downstream callees for a symbol or entity_id.
func (s *Service) GetCallees(
	ctx context.Context,
	req TraversalRequest,
) (apicontract.ResponseEnvelope, error) {
	return s.observe(ToolGetCallees, func() (apicontract.ResponseEnvelope, bool, error) {
		return s.runTraversal(ctx, ToolGetCallees, "callees", req)
	})
}

func (s *Service) runTraversal(
	ctx context.Context,
	toolName string,
	direction string,
	req TraversalRequest,
) (apicontract.ResponseEnvelope, bool, error) {
	if s.reader == nil {
		return errorEnvelope(toolName, apicontract.ErrorCodeBackendUnavailable, "localgraph reader is not configured", nil), false, nil
	}
	entityID, normalized, parsedFields, errEnv := s.validateTraversalRequest(ctx, toolName, req)
	if errEnv != nil {
		return *errEnv, false, nil
	}

	targetUID, targetSym, resolveEnv, err := s.resolveSymbolSelector(ctx, toolName, "target", entityID, normalized.Symbol)
	if err != nil {
		return resolveEnv, false, err
	}
	if resolveEnv.Error != nil {
		return resolveEnv, false, nil
	}

	var hits []localgraph.TraversalHit
	var total int
	if direction == "callers" {
		hits, total, err = s.reader.GetCallers(ctx, targetUID, normalized.MaxDepth, normalized.Limit, normalized.Offset)
	} else {
		hits, total, err = s.reader.GetCallees(ctx, targetUID, normalized.MaxDepth, normalized.Limit, normalized.Offset)
	}
	if err != nil {
		env, wrapped := storeErrorEnvelope(toolName, direction, err)
		return env, false, wrapped
	}

	freshness, status, envErr, err := s.readFreshnessAndStatus(ctx, toolName)
	if err != nil {
		return envErr, false, err
	}

	var evidence extractorEvidence
	if targetSym != nil {
		evidence.add(targetSym.Extractor)
	}
	for _, h := range hits {
		evidence.add(h.Symbol.Extractor)
	}
	effective := evidence.effective(status.Extractors)
	basis := effective.basis(nil)
	level := apicontract.TruthLevelDerived
	if isFreshnessStaleOrUnavailable(freshness.State) {
		level = apicontract.TruthLevelFallback
	}
	reason := fmt.Sprintf(
		"%s traversal derived from %s%s",
		direction,
		describeCallGraphBasis(basis, effective),
		freshnessReasonSuffix(freshness),
	)
	truth := newTruthEnvelope(toolName, level, basis, freshness, reason)

	nextOff, truncated := nextOffsetPtr(normalized.Offset, len(hits), total)
	data := TraversalData{
		Store:      StoreKindSQLite,
		Direction:  direction,
		TargetUID:  targetUID,
		Target:     targetSym,
		MaxDepth:   normalized.MaxDepth,
		Items:      nonNilHits(hits),
		Count:      len(hits),
		Total:      total,
		Limit:      normalized.Limit,
		Offset:     normalized.Offset,
		Truncated:  truncated,
		NextOffset: nextOff,
	}
	projected, err := projectDataList(data, "items", parsedFields)
	if err != nil {
		env, wrapped := storeErrorEnvelope(toolName, "project_fields", err)
		return env, false, wrapped
	}
	return apicontract.ResponseEnvelope{Data: projected, Truth: truth}, false, nil
}

func (s *Service) validateTraversalRequest(
	ctx context.Context,
	toolName string,
	req TraversalRequest,
) (string, TraversalRequest, [][]string, *apicontract.ResponseEnvelope) {
	entityID := strings.TrimSpace(req.EntityID)
	uidAlias := strings.TrimSpace(req.UID)
	if entityID != "" && uidAlias != "" && entityID != uidAlias {
		env := errorEnvelope(toolName, apicontract.ErrorCodeInvalidArgument, "entity_id and uid must match when both are provided", nil)
		return "", req, nil, &env
	}
	if entityID == "" {
		entityID = uidAlias
	}
	if entityID == "" && strings.TrimSpace(req.Symbol) == "" {
		env := errorEnvelope(toolName, apicontract.ErrorCodeInvalidArgument, "symbol or entity_id is required", nil)
		return "", req, nil, &env
	}
	if req.MaxDepth == 0 {
		req.MaxDepth = DefaultTraversalMaxDepth
	}
	if req.MaxDepth < 1 || req.MaxDepth > MaxTraversalDepth {
		env := errorEnvelope(
			toolName,
			apicontract.ErrorCodeInvalidArgument,
			fmt.Sprintf("max_depth must be between 1 and %d", MaxTraversalDepth),
			nil,
		)
		return "", req, nil, &env
	}
	if req.Limit == 0 {
		req.Limit = DefaultTraversalLimit
	}
	if req.Limit < 1 || req.Limit > MaxTraversalLimit {
		env := errorEnvelope(
			toolName,
			apicontract.ErrorCodeInvalidArgument,
			fmt.Sprintf("limit must be between 1 and %d", MaxTraversalLimit),
			nil,
		)
		return "", req, nil, &env
	}
	if req.Offset < 0 || req.Offset > MaxStandardOffset {
		env := errorEnvelope(
			toolName,
			apicontract.ErrorCodeInvalidArgument,
			fmt.Sprintf("offset must be between 0 and %d", MaxStandardOffset),
			nil,
		)
		return "", req, nil, &env
	}
	parsedFields, err := validateAndParseFields(req.Fields)
	if err != nil {
		env := errorEnvelope(toolName, apicontract.ErrorCodeInvalidArgument, err.Error(), nil)
		return "", req, nil, &env
	}
	if envErr := s.validateRepoID(ctx, toolName, req.RepoID); envErr != nil {
		return "", req, nil, envErr
	}
	return entityID, req, parsedFields, nil
}

func (s *Service) readFreshnessAndStatus(
	ctx context.Context,
	toolName string,
) (apicontract.TruthFreshness, localgraph.IndexStatus, apicontract.ResponseEnvelope, error) {
	status, err := s.reader.Status(ctx)
	if err != nil {
		env, wrapped := storeErrorEnvelope(toolName, "status", err)
		return apicontract.TruthFreshness{}, localgraph.IndexStatus{}, env, wrapped
	}
	report, err := s.reader.CheckFreshness(ctx, s.worktreeRoot())
	if err != nil {
		env, wrapped := storeErrorEnvelope(toolName, "check_freshness", err)
		return apicontract.TruthFreshness{}, status, env, wrapped
	}
	return buildTruthFreshness(report, s.now()), status, apicontract.ResponseEnvelope{}, nil
}

func (s *Service) resolveSymbolSelector(
	ctx context.Context,
	toolName string,
	role string,
	entityID string,
	symbolName string,
) (string, *localgraph.SymbolRecord, apicontract.ResponseEnvelope, error) {
	if trimmed := strings.TrimSpace(entityID); trimmed != "" {
		return trimmed, nil, apicontract.ResponseEnvelope{}, nil
	}
	name := strings.TrimSpace(symbolName)
	matches, total, err := s.reader.FindSymbols(ctx, localgraph.SymbolQuery{
		Symbol:    name,
		MatchMode: "exact",
		Limit:     ambiguousCandidateSampleLimit,
		Offset:    0,
	})
	if err != nil {
		env, wrapped := storeErrorEnvelope(toolName, "resolve_"+role, err)
		return "", nil, env, wrapped
	}
	if len(matches) == 0 {
		return "", nil, errorEnvelope(
			toolName,
			apicontract.ErrorCodeNotFound,
			fmt.Sprintf("%s symbol %q not found in local SQLite index", role, name),
			map[string]any{"symbol": name, "role": role},
		), nil
	}
	if len(matches) > 1 || total > 1 {
		candidates := make([]map[string]any, 0, len(matches))
		for _, m := range matches {
			candidates = append(candidates, map[string]any{
				"entity_id":  m.UID,
				"qualified":  m.Qualified,
				"path":       m.Path,
				"start_line": m.StartLine,
				"kind":       m.Kind,
			})
		}
		return "", nil, errorEnvelope(
			toolName,
			apicontract.ErrorCodeAmbiguous,
			fmt.Sprintf("%s symbol %q matched %d definitions; pass an explicit entity_id", role, name, maxInt(len(matches), total)),
			map[string]any{"symbol": name, "role": role, "candidates": candidates},
		), nil
	}
	sym := matches[0]
	return sym.UID, &sym, apicontract.ResponseEnvelope{}, nil
}

func (s *Service) validateRepoID(ctx context.Context, toolName string, repoID string) *apicontract.ResponseEnvelope {
	trimmed := strings.TrimSpace(repoID)
	if trimmed == "" {
		return nil
	}
	root := strings.TrimSpace(s.worktreeRoot())
	if s.cfg.RepoID != "" && trimmed == strings.TrimSpace(s.cfg.RepoID) {
		return nil
	}
	if root != "" {
		cleanRoot := filepath.Clean(root)
		if trimmed == root || filepath.Clean(trimmed) == cleanRoot {
			return nil
		}
		base := filepath.Base(cleanRoot)
		if base != "" && base != "." && base != string(filepath.Separator) && trimmed == base {
			return nil
		}
	}
	if s.reader != nil {
		if status, err := s.reader.Status(ctx); err == nil {
			if status.WorktreeID != "" && trimmed == status.WorktreeID {
				return nil
			}
			if status.WorktreeRoot != "" && filepath.Clean(trimmed) == filepath.Clean(status.WorktreeRoot) {
				return nil
			}
		}
	}
	env := errorEnvelope(
		toolName,
		apicontract.ErrorCodeInvalidArgument,
		fmt.Sprintf("repo_id %q does not match the local indexed worktree", trimmed),
		map[string]any{"repo_id": trimmed},
	)
	return &env
}

func mergeEntityTypes(single string, many []string) []string {
	var merged []string
	if s := strings.TrimSpace(single); s != "" {
		merged = append(merged, s)
	}
	for _, item := range many {
		if s := strings.TrimSpace(item); s != "" {
			merged = append(merged, s)
		}
	}
	return apicontract.UniqueSortedStrings(merged)
}

func nonNilSymbols(in []localgraph.SymbolRecord) []localgraph.SymbolRecord {
	if in == nil {
		return []localgraph.SymbolRecord{}
	}
	return in
}

func nonNilHits(in []localgraph.TraversalHit) []localgraph.TraversalHit {
	if in == nil {
		return []localgraph.TraversalHit{}
	}
	return in
}

func nonNilChains(in []localgraph.CallChain) []localgraph.CallChain {
	if in == nil {
		return []localgraph.CallChain{}
	}
	return in
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
