// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraphquery

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/storage/localgraph"
)

type extractorEvidence struct {
	hasGoAST      bool
	hasTreeSitter bool
	hasLexical    bool
}

func (e *extractorEvidence) add(extractor string) {
	switch strings.TrimSpace(extractor) {
	case localgraph.ExtractorGoAST:
		e.hasGoAST = true
	case localgraph.ExtractorTreeSitter:
		e.hasTreeSitter = true
	case localgraph.ExtractorLexical:
		e.hasLexical = true
	}
}

func (e *extractorEvidence) addAll(extractors []string) {
	for _, ext := range extractors {
		e.add(ext)
	}
}

func (e *extractorEvidence) empty() bool {
	return !e.hasGoAST && !e.hasTreeSitter && !e.hasLexical
}

func (e extractorEvidence) effective(fallbackExtractors []string) extractorEvidence {
	if e.empty() {
		e.addAll(fallbackExtractors)
	}
	return e
}

func (e extractorEvidence) hasSemantic() bool {
	return e.hasGoAST || e.hasTreeSitter
}

func (e extractorEvidence) basis(fallbackExtractors []string) apicontract.TruthBasis {
	eff := e.effective(fallbackExtractors)
	switch {
	case eff.hasSemantic() && !eff.hasLexical:
		return apicontract.TruthBasisSemanticFacts
	case !eff.hasSemantic() && eff.hasLexical:
		return apicontract.TruthBasisContentIndex
	default:
		return apicontract.TruthBasisHybrid
	}
}

func (e extractorEvidence) allGoAST() bool {
	return e.hasGoAST && !e.hasTreeSitter && !e.hasLexical
}

func describeCallGraphBasis(basis apicontract.TruthBasis, ev extractorEvidence) string {
	switch basis {
	case apicontract.TruthBasisSemanticFacts:
		switch {
		case ev.hasGoAST && !ev.hasTreeSitter:
			return "pure-Go go/ast, no type checking"
		case !ev.hasGoAST && ev.hasTreeSitter:
			return "tree-sitter AST, no type checking"
		case ev.hasGoAST && ev.hasTreeSitter:
			return "mixed pure-Go go/ast and tree-sitter AST, no type checking"
		default:
			return "local SQLite call-graph edges (no type checking)"
		}
	case apicontract.TruthBasisContentIndex:
		return "lexical extractor"
	case apicontract.TruthBasisHybrid:
		switch {
		case ev.hasGoAST && ev.hasTreeSitter && ev.hasLexical:
			return "mixed pure-Go go/ast, tree-sitter AST, and lexical extractor"
		case ev.hasTreeSitter && ev.hasLexical:
			return "mixed tree-sitter AST, no type checking and lexical extractor"
		case ev.hasGoAST && ev.hasLexical:
			return "mixed pure-Go go/ast, no type checking and lexical extractor"
		default:
			return "local SQLite call-graph edges (pure-Go go/ast, tree-sitter AST, or lexical extractor)"
		}
	case apicontract.TruthBasisAuthoritativeGraph,
		apicontract.TruthBasisRuntimeState,
		apicontract.TruthBasisNoBackendRead:
		return "local SQLite call-graph edges (pure-Go go/ast, tree-sitter AST, or lexical extractor)"
	}
	return "local SQLite call-graph edges (pure-Go go/ast, tree-sitter AST, or lexical extractor)"
}

func describeSymbolBasis(basis apicontract.TruthBasis, ev extractorEvidence, exactProven bool) string {
	switch basis {
	case apicontract.TruthBasisSemanticFacts:
		switch {
		case ev.hasGoAST && !ev.hasTreeSitter:
			if exactProven {
				return "pure-Go go/ast declarations (parity-proven, fresh local index)"
			}
			return "pure-Go go/ast declarations (exact parity unverified)"
		case !ev.hasGoAST && ev.hasTreeSitter:
			return "tree-sitter AST declarations (no type checking)"
		case ev.hasGoAST && ev.hasTreeSitter:
			return "mixed pure-Go go/ast and tree-sitter AST declarations (no type checking)"
		default:
			return "local SQLite symbol index"
		}
	case apicontract.TruthBasisContentIndex:
		return "lexical extractor symbol definitions"
	case apicontract.TruthBasisHybrid:
		switch {
		case ev.hasGoAST && ev.hasTreeSitter && ev.hasLexical:
			return "mixed pure-Go go/ast, tree-sitter AST, and lexical extractor symbol definitions"
		case ev.hasTreeSitter && ev.hasLexical:
			return "mixed tree-sitter AST and lexical extractor symbol definitions"
		case ev.hasGoAST && ev.hasLexical:
			return "mixed pure-Go go/ast and lexical extractor symbol definitions"
		default:
			return "local SQLite symbol index"
		}
	case apicontract.TruthBasisAuthoritativeGraph,
		apicontract.TruthBasisRuntimeState,
		apicontract.TruthBasisNoBackendRead:
		return "local SQLite symbol index"
	}
	return "local SQLite symbol index"
}

func buildTruthFreshness(report localgraph.FreshnessReport, now time.Time) apicontract.TruthFreshness {
	state := mapFreshnessState(report.State)
	detail := strings.TrimSpace(report.Reason)
	if detail == "" && state == apicontract.FreshnessStale {
		detail = fmt.Sprintf(
			"local SQLite index trails working tree (%d changed, %d deleted files)",
			report.ChangedFiles,
			report.DeletedFiles,
		)
	}
	if detail == "" && state == apicontract.FreshnessUnavailable {
		detail = "local SQLite index freshness could not be verified"
	}
	return apicontract.TruthFreshness{
		State:      state,
		ObservedAt: now.UTC().Format(time.RFC3339),
		Detail:     detail,
	}
}

func mapFreshnessState(raw string) apicontract.FreshnessState {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(apicontract.FreshnessFresh):
		return apicontract.FreshnessFresh
	case string(apicontract.FreshnessStale):
		return apicontract.FreshnessStale
	case string(apicontract.FreshnessBuilding):
		return apicontract.FreshnessBuilding
	default:
		return apicontract.FreshnessUnavailable
	}
}

func isFreshnessStaleOrUnavailable(state apicontract.FreshnessState) bool {
	switch state {
	case apicontract.FreshnessFresh:
		return false
	case apicontract.FreshnessStale,
		apicontract.FreshnessBuilding,
		apicontract.FreshnessUnavailable:
		return true
	}
	return true
}

func newTruthEnvelope(
	toolName string,
	level apicontract.TruthLevel,
	basis apicontract.TruthBasis,
	freshness apicontract.TruthFreshness,
	reason string,
) *apicontract.TruthEnvelope {
	// Never allow authoritative_graph in local SQLite mode (C3.3).
	if basis == apicontract.TruthBasisAuthoritativeGraph {
		basis = apicontract.TruthBasisHybrid
	}
	return &apicontract.TruthEnvelope{
		Level:      level,
		Capability: "localgraph." + toolName,
		Profile:    apicontract.ProfileLocalLightweight,
		Basis:      basis,
		Backend:    "", // Always omit truth.backend; store="sqlite" lives in data (C3.1).
		Freshness:  freshness,
		Reason:     strings.TrimSpace(reason),
	}
}

func errorEnvelope(
	toolName string,
	code apicontract.ErrorCode,
	message string,
	details map[string]any,
) apicontract.ResponseEnvelope {
	capName := ""
	if strings.TrimSpace(toolName) != "" {
		capName = "localgraph." + toolName
	}
	return apicontract.ResponseEnvelope{
		Data:  nil,
		Truth: nil,
		Error: &apicontract.ErrorEnvelope{
			Code:       code,
			Message:    strings.TrimSpace(message),
			Capability: capName,
			Details:    details,
		},
	}
}

func storeErrorEnvelope(toolName string, op string, err error) (apicontract.ResponseEnvelope, error) {
	wrapped := fmt.Errorf("localgraphquery %s (%s): %w", toolName, op, err)
	code := apicontract.ErrorCodeInternalError
	switch {
	case errors.Is(err, localgraph.ErrStoreBusy):
		code = apicontract.ErrorCodeOverloaded
	case errors.Is(err, localgraph.ErrNotIndexed):
		code = apicontract.ErrorCodeBackendUnavailable
	case errors.Is(err, context.DeadlineExceeded):
		code = apicontract.ErrorCodeBackendTimeout
	}
	return errorEnvelope(toolName, code, wrapped.Error(), nil), wrapped
}

func freshnessReasonSuffix(freshness apicontract.TruthFreshness) string {
	switch freshness.State {
	case apicontract.FreshnessFresh:
		return ""
	case apicontract.FreshnessStale:
		return "; local SQLite index is stale relative to working tree"
	case apicontract.FreshnessBuilding:
		return "; local SQLite index is currently building"
	case apicontract.FreshnessUnavailable:
		return "; local SQLite index freshness is unavailable"
	}
	return "; local SQLite index freshness is unavailable"
}

func nextOffsetPtr(offset, count, total int) (*int, bool) {
	if offset+count < total {
		next := offset + count
		return &next, true
	}
	return nil, false
}
