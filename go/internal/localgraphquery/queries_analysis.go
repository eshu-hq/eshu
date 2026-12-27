// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraphquery

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/storage/localgraph"
)

// FindFunctionCallChain finds bounded call chains between two symbols in the local worktree.
func (s *Service) FindFunctionCallChain(
	ctx context.Context,
	req FindFunctionCallChainRequest,
) (apicontract.ResponseEnvelope, error) {
	return s.observe(ToolFindFunctionCallChain, func() (apicontract.ResponseEnvelope, bool, error) {
		return s.findFunctionCallChain(ctx, req)
	})
}

func (s *Service) findFunctionCallChain(
	ctx context.Context,
	req FindFunctionCallChainRequest,
) (apicontract.ResponseEnvelope, bool, error) {
	if s.reader == nil {
		return errorEnvelope(ToolFindFunctionCallChain, apicontract.ErrorCodeBackendUnavailable, "localgraph reader is not configured", nil), false, nil
	}
	normalized, parsedFields, errEnv := s.validateCallChainRequest(ctx, req)
	if errEnv != nil {
		return *errEnv, false, nil
	}

	startUID, startSym, resolveEnv, err := s.resolveSymbolSelector(ctx, ToolFindFunctionCallChain, "start", normalized.StartEntityID, normalized.Start)
	if err != nil {
		return resolveEnv, false, err
	}
	if resolveEnv.Error != nil {
		return resolveEnv, false, nil
	}

	endUID, endSym, resolveEnv, err := s.resolveSymbolSelector(ctx, ToolFindFunctionCallChain, "end", normalized.EndEntityID, normalized.End)
	if err != nil {
		return resolveEnv, false, err
	}
	if resolveEnv.Error != nil {
		return resolveEnv, false, nil
	}

	chains, total, err := s.reader.FindCallChains(ctx, startUID, endUID, normalized.MaxDepth, normalized.Limit, normalized.Offset)
	if err != nil {
		env, wrapped := storeErrorEnvelope(ToolFindFunctionCallChain, "find_call_chains", err)
		return env, false, wrapped
	}

	freshness, status, envErr, err := s.readFreshnessAndStatus(ctx, ToolFindFunctionCallChain)
	if err != nil {
		return envErr, false, err
	}

	var evidence extractorEvidence
	if startSym != nil {
		evidence.add(startSym.Extractor)
	}
	if endSym != nil {
		evidence.add(endSym.Extractor)
	}
	for _, ch := range chains {
		for _, node := range ch.Nodes {
			evidence.add(node.Extractor)
		}
	}
	effective := evidence.effective(status.Extractors)
	basis := effective.basis(nil)
	level := apicontract.TruthLevelDerived
	if isFreshnessStaleOrUnavailable(freshness.State) {
		level = apicontract.TruthLevelFallback
	}
	reason := fmt.Sprintf(
		"call chains derived from %s%s",
		describeCallGraphBasis(basis, effective),
		freshnessReasonSuffix(freshness),
	)
	truth := newTruthEnvelope(ToolFindFunctionCallChain, level, basis, freshness, reason)

	nextOff, truncated := nextOffsetPtr(normalized.Offset, len(chains), total)
	data := CallChainData{
		Store:      StoreKindSQLite,
		StartUID:   startUID,
		EndUID:     endUID,
		MaxDepth:   normalized.MaxDepth,
		Chains:     nonNilChains(chains),
		Count:      len(chains),
		Total:      total,
		Limit:      normalized.Limit,
		Offset:     normalized.Offset,
		Truncated:  truncated,
		NextOffset: nextOff,
	}
	projected, err := projectDataList(data, "chains", parsedFields)
	if err != nil {
		env, wrapped := storeErrorEnvelope(ToolFindFunctionCallChain, "project_fields", err)
		return env, false, wrapped
	}
	return apicontract.ResponseEnvelope{Data: projected, Truth: truth}, false, nil
}

func (s *Service) validateCallChainRequest(
	ctx context.Context,
	req FindFunctionCallChainRequest,
) (FindFunctionCallChainRequest, [][]string, *apicontract.ResponseEnvelope) {
	// Reject unsupported hosted cross-repo arguments explicitly (C4.1).
	if req.CrossRepo {
		env := errorEnvelope(ToolFindFunctionCallChain, apicontract.ErrorCodeInvalidArgument, "cross_repo is not supported in local single-worktree mode", nil)
		return req, nil, &env
	}
	if strings.TrimSpace(req.StartRepoID) != "" {
		env := errorEnvelope(ToolFindFunctionCallChain, apicontract.ErrorCodeInvalidArgument, "start_repo_id is not supported in local single-worktree mode", nil)
		return req, nil, &env
	}
	if strings.TrimSpace(req.EndRepoID) != "" {
		env := errorEnvelope(ToolFindFunctionCallChain, apicontract.ErrorCodeInvalidArgument, "end_repo_id is not supported in local single-worktree mode", nil)
		return req, nil, &env
	}
	if strings.TrimSpace(req.Start) == "" && strings.TrimSpace(req.StartEntityID) == "" {
		env := errorEnvelope(ToolFindFunctionCallChain, apicontract.ErrorCodeInvalidArgument, "start or start_entity_id is required", nil)
		return req, nil, &env
	}
	if strings.TrimSpace(req.End) == "" && strings.TrimSpace(req.EndEntityID) == "" {
		env := errorEnvelope(ToolFindFunctionCallChain, apicontract.ErrorCodeInvalidArgument, "end or end_entity_id is required", nil)
		return req, nil, &env
	}
	if req.MaxDepth == 0 {
		req.MaxDepth = DefaultCallChainMaxDepth
	}
	if req.MaxDepth < 1 || req.MaxDepth > MaxCallChainDepth {
		env := errorEnvelope(
			ToolFindFunctionCallChain,
			apicontract.ErrorCodeInvalidArgument,
			fmt.Sprintf("max_depth must be between 1 and %d", MaxCallChainDepth),
			nil,
		)
		return req, nil, &env
	}
	if req.Limit == 0 {
		req.Limit = DefaultCallChainLimit
	}
	if req.Limit < 1 || req.Limit > MaxCallChainLimit {
		env := errorEnvelope(
			ToolFindFunctionCallChain,
			apicontract.ErrorCodeInvalidArgument,
			fmt.Sprintf("limit must be between 1 and %d", MaxCallChainLimit),
			nil,
		)
		return req, nil, &env
	}
	if req.Offset < 0 || req.Offset > MaxCallChainOffset {
		env := errorEnvelope(
			ToolFindFunctionCallChain,
			apicontract.ErrorCodeInvalidArgument,
			fmt.Sprintf("offset must be between 0 and %d", MaxCallChainOffset),
			nil,
		)
		return req, nil, &env
	}
	parsedFields, err := validateAndParseFields(req.Fields)
	if err != nil {
		env := errorEnvelope(ToolFindFunctionCallChain, apicontract.ErrorCodeInvalidArgument, err.Error(), nil)
		return req, nil, &env
	}
	if envErr := s.validateRepoID(ctx, ToolFindFunctionCallChain, req.RepoID); envErr != nil {
		return req, nil, envErr
	}
	return req, parsedFields, nil
}

// FindDeadCode returns static dead-code candidates capped at truth.level <= derived.
func (s *Service) FindDeadCode(
	ctx context.Context,
	req FindDeadCodeRequest,
) (apicontract.ResponseEnvelope, error) {
	return s.observe(ToolFindDeadCode, func() (apicontract.ResponseEnvelope, bool, error) {
		return s.findDeadCode(ctx, req)
	})
}

func (s *Service) findDeadCode(
	ctx context.Context,
	req FindDeadCodeRequest,
) (apicontract.ResponseEnvelope, bool, error) {
	if s.reader == nil {
		return errorEnvelope(ToolFindDeadCode, apicontract.ErrorCodeBackendUnavailable, "localgraph reader is not configured", nil), false, nil
	}
	if req.Limit == 0 {
		req.Limit = DefaultDeadCodeLimit
	}
	if req.Limit < 1 || req.Limit > MaxDeadCodeLimit {
		return errorEnvelope(
			ToolFindDeadCode,
			apicontract.ErrorCodeInvalidArgument,
			fmt.Sprintf("limit must be between 1 and %d", MaxDeadCodeLimit),
			nil,
		), false, nil
	}
	if req.Offset < 0 || req.Offset > MaxDeadCodeOffset {
		return errorEnvelope(
			ToolFindDeadCode,
			apicontract.ErrorCodeInvalidArgument,
			fmt.Sprintf("offset must be between 0 and %d", MaxDeadCodeOffset),
			nil,
		), false, nil
	}
	parsedFields, err := validateAndParseFields(req.Fields)
	if err != nil {
		return errorEnvelope(ToolFindDeadCode, apicontract.ErrorCodeInvalidArgument, err.Error(), nil), false, nil
	}
	if envErr := s.validateRepoID(ctx, ToolFindDeadCode, req.RepoID); envErr != nil {
		return *envErr, false, nil
	}

	excluded := apicontract.NonEmptyStrings(req.ExcludeDecoratedWith)
	items, total, err := s.reader.FindDeadCode(ctx, localgraph.DeadCodeQuery{
		ExcludeDecoratedWith: excluded,
		Limit:                req.Limit,
		Offset:               req.Offset,
	})
	if err != nil {
		env, wrapped := storeErrorEnvelope(ToolFindDeadCode, "find_dead_code", err)
		return env, false, wrapped
	}

	freshness, status, envErr, err := s.readFreshnessAndStatus(ctx, ToolFindDeadCode)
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
	}
	reason := fmt.Sprintf(
		"static dead-code candidates from %s cannot rule out dynamic dispatch; blind spots: %s%s",
		describeCallGraphBasis(basis, effective),
		deadCodeBlindSpotSummary,
		freshnessReasonSuffix(freshness),
	)
	truth := newTruthEnvelope(ToolFindDeadCode, level, basis, freshness, reason)

	nextOff, truncated := nextOffsetPtr(req.Offset, len(items), total)
	data := DeadCodeData{
		Store:                StoreKindSQLite,
		ExcludeDecoratedWith: excluded,
		Items:                nonNilSymbols(items),
		Count:                len(items),
		Total:                total,
		Limit:                req.Limit,
		Offset:               req.Offset,
		Truncated:            truncated,
		NextOffset:           nextOff,
	}
	projected, err := projectDataList(data, "items", parsedFields)
	if err != nil {
		env, wrapped := storeErrorEnvelope(ToolFindDeadCode, "project_fields", err)
		return env, false, wrapped
	}
	return apicontract.ResponseEnvelope{Data: projected, Truth: truth}, false, nil
}

// GetIndexStatus returns live SQLite index health, freshness, and query metrics.
func (s *Service) GetIndexStatus(
	ctx context.Context,
	req GetIndexStatusRequest,
) (apicontract.ResponseEnvelope, error) {
	return s.observe(ToolGetIndexStatus, func() (apicontract.ResponseEnvelope, bool, error) {
		return s.getIndexStatus(ctx, req)
	})
}

func (s *Service) getIndexStatus(
	ctx context.Context,
	req GetIndexStatusRequest,
) (apicontract.ResponseEnvelope, bool, error) {
	if s.reader == nil {
		return errorEnvelope(ToolGetIndexStatus, apicontract.ErrorCodeBackendUnavailable, "localgraph reader is not configured", nil), false, nil
	}
	parsedFields, err := validateAndParseFields(req.Fields)
	if err != nil {
		return errorEnvelope(ToolGetIndexStatus, apicontract.ErrorCodeInvalidArgument, err.Error(), nil), false, nil
	}

	status, err := s.reader.Status(ctx)
	if err != nil {
		env, wrapped := storeErrorEnvelope(ToolGetIndexStatus, "status", err)
		return env, false, wrapped
	}
	if status.Store == "" {
		status.Store = StoreKindSQLite
	}

	report, err := s.reader.CheckFreshness(ctx, s.worktreeRoot())
	if err != nil {
		env, wrapped := storeErrorEnvelope(ToolGetIndexStatus, "check_freshness", err)
		return env, false, wrapped
	}
	freshness := buildTruthFreshness(report, s.now())
	truth := newTruthEnvelope(
		ToolGetIndexStatus,
		apicontract.TruthLevelDerived,
		apicontract.TruthBasisRuntimeState,
		freshness,
		"local SQLite index runtime state and counters"+freshnessReasonSuffix(freshness),
	)

	data := IndexStatusData{
		Store:        StoreKindSQLite,
		Status:       status,
		Freshness:    report,
		QueryMetrics: s.metrics.snapshot(),
	}
	projected, err := projectDataObject(data, parsedFields, "store")
	if err != nil {
		env, wrapped := storeErrorEnvelope(ToolGetIndexStatus, "project_fields", err)
		return env, false, wrapped
	}
	return apicontract.ResponseEnvelope{Data: projected, Truth: truth}, false, nil
}
