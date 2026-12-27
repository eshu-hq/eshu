// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraphquery

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/storage/localgraph"
)

// DetectChanges computes the 1-call git-diff blast radius: changed files,
// enclosing modified symbols, bounded upstream production callers, affected
// tests, and deterministic risk scoring.
func (s *Service) DetectChanges(
	ctx context.Context,
	req DetectChangesRequest,
) (apicontract.ResponseEnvelope, error) {
	return s.observe(ToolDetectChanges, func() (apicontract.ResponseEnvelope, bool, error) {
		return s.detectChanges(ctx, req)
	})
}

func (s *Service) detectChanges(
	ctx context.Context,
	req DetectChangesRequest,
) (apicontract.ResponseEnvelope, bool, error) {
	if s.reader == nil {
		return errorEnvelope(ToolDetectChanges, apicontract.ErrorCodeBackendUnavailable, "localgraph reader is not configured", nil), false, nil
	}
	normalized, parsedFields, errEnv := s.validateDetectChangesRequest(ctx, req)
	if errEnv != nil {
		return *errEnv, false, nil
	}

	changedFiles, err := collectChangedFiles(
		ctx,
		s.gitRunner,
		s.worktreeRoot(),
		normalized.BaseRef,
		normalized.Staged,
		normalized.IncludeUntracked,
	)
	if err != nil {
		env, wrapped := storeErrorEnvelope(ToolDetectChanges, "git_diff", err)
		return env, false, wrapped
	}

	freshness, status, envErr, err := s.readFreshnessAndStatus(ctx, ToolDetectChanges)
	if err != nil {
		return envErr, false, err
	}

	allSymbols, err := s.collectChangedSymbols(ctx, changedFiles)
	if err != nil {
		env, wrapped := storeErrorEnvelope(ToolDetectChanges, "symbols_by_file_ranges", err)
		return env, false, wrapped
	}

	pageSymbols, totalSymbols, nextOff, truncated := paginateSymbols(allSymbols, normalized.Offset, normalized.Limit)
	impacts, affectedTests, summary, evidence, err := s.buildChangeImpacts(
		ctx,
		changedFiles,
		allSymbols,
		pageSymbols,
		normalized.MaxDepth,
		normalized.MaxCallersPerSymbol,
	)
	if err != nil {
		env, wrapped := storeErrorEnvelope(ToolDetectChanges, "get_callers", err)
		return env, false, wrapped
	}

	risk, riskReasons := scoreChangeRisk(summary)

	data := DetectChangesData{
		Store:          StoreKindSQLite,
		FileListTruth:  FileListTruthExact,
		BaseRef:        normalized.BaseRef,
		Staged:         normalized.Staged,
		Risk:           risk,
		RiskReasons:    riskReasons,
		Summary:        summary,
		ChangedFiles:   nonNilChangedFiles(changedFiles),
		ChangedSymbols: impacts,
		AffectedTests:  affectedTests,
		Count:          len(impacts),
		Total:          totalSymbols,
		Limit:          normalized.Limit,
		Offset:         normalized.Offset,
		Truncated:      truncated,
		NextOffset:     nextOff,
	}

	effective := evidence.effective(status.Extractors)
	basis := effective.basis(nil)
	level := apicontract.TruthLevelDerived
	if isFreshnessStaleOrUnavailable(freshness.State) {
		level = apicontract.TruthLevelFallback
	}
	reason := fmt.Sprintf(
		"git diff changed_files list is exact; call-graph blast radius is derived from %s%s",
		describeCallGraphBasis(basis, effective),
		freshnessReasonSuffix(freshness),
	)
	truth := newTruthEnvelope(ToolDetectChanges, level, basis, freshness, reason)

	projected, err := projectDataList(data, "changed_symbols", parsedFields)
	if err != nil {
		env, wrapped := storeErrorEnvelope(ToolDetectChanges, "project_fields", err)
		return env, false, wrapped
	}
	return apicontract.ResponseEnvelope{Data: projected, Truth: truth}, false, nil
}

func (s *Service) validateDetectChangesRequest(
	ctx context.Context,
	req DetectChangesRequest,
) (DetectChangesRequest, [][]string, *apicontract.ResponseEnvelope) {
	if err := validateBaseRef(req.BaseRef); err != nil {
		env := errorEnvelope(ToolDetectChanges, apicontract.ErrorCodeInvalidArgument, err.Error(), nil)
		return req, nil, &env
	}
	req.BaseRef = strings.TrimSpace(req.BaseRef)
	if req.MaxDepth == 0 {
		req.MaxDepth = DefaultDetectChangesMaxDepth
	}
	if req.MaxDepth < 1 || req.MaxDepth > MaxDetectChangesDepth {
		env := errorEnvelope(
			ToolDetectChanges,
			apicontract.ErrorCodeInvalidArgument,
			fmt.Sprintf("max_depth must be between 1 and %d", MaxDetectChangesDepth),
			nil,
		)
		return req, nil, &env
	}
	if req.MaxCallersPerSymbol == 0 {
		req.MaxCallersPerSymbol = DefaultDetectChangesCallers
	}
	if req.MaxCallersPerSymbol < 1 || req.MaxCallersPerSymbol > MaxDetectChangesCallers {
		env := errorEnvelope(
			ToolDetectChanges,
			apicontract.ErrorCodeInvalidArgument,
			fmt.Sprintf("max_callers_per_symbol must be between 1 and %d", MaxDetectChangesCallers),
			nil,
		)
		return req, nil, &env
	}
	if req.Limit == 0 {
		req.Limit = DefaultDetectChangesLimit
	}
	if req.Limit < 1 || req.Limit > MaxDetectChangesLimit {
		env := errorEnvelope(
			ToolDetectChanges,
			apicontract.ErrorCodeInvalidArgument,
			fmt.Sprintf("limit must be between 1 and %d", MaxDetectChangesLimit),
			nil,
		)
		return req, nil, &env
	}
	if req.Offset < 0 || req.Offset > MaxStandardOffset {
		env := errorEnvelope(
			ToolDetectChanges,
			apicontract.ErrorCodeInvalidArgument,
			fmt.Sprintf("offset must be between 0 and %d", MaxStandardOffset),
			nil,
		)
		return req, nil, &env
	}
	parsedFields, err := validateAndParseFields(req.Fields)
	if err != nil {
		env := errorEnvelope(ToolDetectChanges, apicontract.ErrorCodeInvalidArgument, err.Error(), nil)
		return req, nil, &env
	}
	if envErr := s.validateRepoID(ctx, ToolDetectChanges, req.RepoID); envErr != nil {
		return req, nil, envErr
	}
	return req, parsedFields, nil
}

func (s *Service) collectChangedSymbols(
	ctx context.Context,
	changedFiles []ChangedFile,
) ([]localgraph.SymbolRecord, error) {
	seen := make(map[string]struct{})
	var symbols []localgraph.SymbolRecord
	for _, cf := range changedFiles {
		if len(cf.Ranges) == 0 {
			continue
		}
		found, err := s.reader.SymbolsByFileRanges(ctx, cf.Path, cf.Ranges)
		if err != nil {
			return nil, fmt.Errorf("lookup symbols for %s: %w", cf.Path, err)
		}
		for _, sym := range found {
			if _, dup := seen[sym.UID]; dup {
				continue
			}
			seen[sym.UID] = struct{}{}
			symbols = append(symbols, sym)
		}
	}
	sort.Slice(symbols, func(i, j int) bool {
		if symbols[i].Path != symbols[j].Path {
			return symbols[i].Path < symbols[j].Path
		}
		if symbols[i].StartLine != symbols[j].StartLine {
			return symbols[i].StartLine < symbols[j].StartLine
		}
		return symbols[i].UID < symbols[j].UID
	})
	return symbols, nil
}

func paginateSymbols(
	all []localgraph.SymbolRecord,
	offset int,
	limit int,
) ([]localgraph.SymbolRecord, int, *int, bool) {
	total := len(all)
	if offset >= total {
		return nil, total, nil, false
	}
	end := offset + limit
	if end > total {
		end = total
	}
	page := all[offset:end]
	nextOff, truncated := nextOffsetPtr(offset, len(page), total)
	return page, total, nextOff, truncated
}

func (s *Service) buildChangeImpacts(
	ctx context.Context,
	changedFiles []ChangedFile,
	allSymbols []localgraph.SymbolRecord,
	pageSymbols []localgraph.SymbolRecord,
	maxDepth int,
	maxCallersPerSymbol int,
) ([]ChangedSymbolImpact, []localgraph.SymbolRecord, DetectChangesSummary, extractorEvidence, error) {
	impacts := make([]ChangedSymbolImpact, 0, len(pageSymbols))
	prodCallerUIDs := make(map[string]struct{})
	directCallerUIDs := make(map[string]struct{})
	crossModuleUIDs := make(map[string]struct{})
	affectedTestsMap := make(map[string]localgraph.SymbolRecord)
	var evidence extractorEvidence

	exportedTouched := 0
	for _, sym := range allSymbols {
		evidence.add(sym.Extractor)
		if sym.Exported {
			exportedTouched++
		}
	}

	for _, sym := range pageSymbols {
		hits, totalCallers, err := s.reader.GetCallers(ctx, sym.UID, maxDepth, maxCallersPerSymbol, 0)
		if err != nil {
			return nil, nil, DetectChangesSummary{}, evidence, fmt.Errorf("callers for %s: %w", sym.UID, err)
		}
		callers := make([]localgraph.TraversalHit, 0, len(hits))
		tests := make([]localgraph.TraversalHit, 0)
		for _, hit := range hits {
			evidence.add(hit.Symbol.Extractor)
			if hit.Symbol.IsTest {
				tests = append(tests, hit)
				affectedTestsMap[hit.Symbol.UID] = hit.Symbol
				continue
			}
			callers = append(callers, hit)
			prodCallerUIDs[hit.Symbol.UID] = struct{}{}
			if hit.Depth == 1 {
				directCallerUIDs[hit.Symbol.UID] = struct{}{}
			}
			if sym.ModulePath != "" && hit.Symbol.ModulePath != "" && sym.ModulePath != hit.Symbol.ModulePath {
				crossModuleUIDs[hit.Symbol.UID] = struct{}{}
			}
		}
		impacts = append(impacts, ChangedSymbolImpact{
			Symbol:           sym,
			Callers:          callers,
			AffectedTests:    tests,
			TotalCallers:     totalCallers,
			CallersTruncated: totalCallers > len(hits),
		})
	}

	affectedTests := make([]localgraph.SymbolRecord, 0, len(affectedTestsMap))
	for _, testSym := range affectedTestsMap {
		affectedTests = append(affectedTests, testSym)
	}
	sort.Slice(affectedTests, func(i, j int) bool {
		if affectedTests[i].Path != affectedTests[j].Path {
			return affectedTests[i].Path < affectedTests[j].Path
		}
		if affectedTests[i].StartLine != affectedTests[j].StartLine {
			return affectedTests[i].StartLine < affectedTests[j].StartLine
		}
		return affectedTests[i].UID < affectedTests[j].UID
	})

	summary := DetectChangesSummary{
		ChangedFilesCount:   len(changedFiles),
		ChangedSymbolsCount: len(allSymbols),
		DirectCallersCount:  len(directCallerUIDs),
		TotalCallersCount:   len(prodCallerUIDs),
		AffectedTestsCount:  len(affectedTests),
		ExportedTouched:     exportedTouched,
		CrossModuleCallers:  len(crossModuleUIDs),
	}
	return impacts, affectedTests, summary, evidence, nil
}

func scoreChangeRisk(summary DetectChangesSummary) (string, []string) {
	var reasons []string
	if summary.ExportedTouched > 0 {
		reasons = append(reasons, fmt.Sprintf("%d exported symbol(s) modified", summary.ExportedTouched))
	}
	if summary.TotalCallersCount > 0 {
		reasons = append(reasons, fmt.Sprintf("%d upstream non-test caller(s) affected", summary.TotalCallersCount))
	}
	if summary.CrossModuleCallers > 0 {
		reasons = append(reasons, fmt.Sprintf("%d cross-module caller(s) reached", summary.CrossModuleCallers))
	}
	if summary.ChangedSymbolsCount >= 5 {
		reasons = append(reasons, fmt.Sprintf("%d enclosing symbol(s) changed", summary.ChangedSymbolsCount))
	}
	if summary.AffectedTestsCount > 0 {
		reasons = append(reasons, fmt.Sprintf("%d affected test symbol(s) identified", summary.AffectedTestsCount))
	}

	switch {
	case summary.TotalCallersCount >= 10,
		summary.CrossModuleCallers >= 3,
		summary.ExportedTouched > 0 && summary.TotalCallersCount >= 5,
		summary.ChangedSymbolsCount >= 15:
		return RiskHigh, reasons
	case summary.TotalCallersCount >= 3,
		summary.ExportedTouched > 0,
		summary.CrossModuleCallers >= 1,
		summary.ChangedSymbolsCount >= 5:
		return RiskMedium, reasons
	default:
		if len(reasons) == 0 {
			reasons = []string{"localized change with low upstream caller fan-in in local index"}
		}
		return RiskLow, reasons
	}
}

func nonNilChangedFiles(in []ChangedFile) []ChangedFile {
	if in == nil {
		return []ChangedFile{}
	}
	return in
}
