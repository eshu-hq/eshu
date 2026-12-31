// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltachain"
	factkeys "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/keys"
	factstreaming "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/streaming"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion/activation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

type (
	IngestionStore           = pgingestion.IngestionStore
	ClaimPlaneFence          = pgingestion.ClaimPlaneFence
	OwedPartition            = pgingestion.OwedPartition
	RepoReopenPendingDrainer = pgingestion.RepoReopenPendingDrainer
	SuccessorPrior           = pgingestion.SuccessorPrior
)

var (
	NewIngestionStore                      = pgingestion.NewIngestionStore
	NewIngestionStoreWithMaintenanceConfig = pgingestion.NewIngestionStoreWithMaintenanceConfig
	NewGenerationFreshnessCheck            = pgingestion.NewGenerationFreshnessCheck
	NewPriorGenerationCheck                = pgingestion.NewPriorGenerationCheck
	NewPriorGenerationID                   = pgingestion.NewPriorGenerationID
	CrossScopeCorrelationReopenDomains     = pgingestion.CrossScopeCorrelationReopenDomains
	newSuccessorObserver                   = pgingestion.NewSuccessorObserver

	uncoveredProjectionWritersQuery = pgshared.UncoveredProjectionWritersQuery

	GraphProjectionPhaseStateSchemaSQL = func() string { return pgshared.GraphProjectionPhaseStateSchemaSQL }

	producerEvidenceFactKindsFromFilter = activation.ProducerEvidenceFactKindsFromFilter

	unchangedGenerationCandidateQuery = pgingestion.UnchangedGenerationCandidateQuery
)

var producerEvidenceFactKindPattern = regexp.MustCompile(`fact_kind\s+IN\s*\(([^)]*)\)|fact_kind\s*=\s*'([^']*)'`)

func fakeAcceptedFactIDRows(args []any) [][]any {
	rows := make([][]any, 0, len(args)/factstreaming.ColumnsPerFactRow)
	for off := 0; off < len(args); off += factstreaming.ColumnsPerFactRow {
		rows = append(rows, []any{args[off].(string)})
	}
	return rows
}

func checkFilterDerivationCoversEveryMention(filter string) error {
	matches := producerEvidenceFactKindPattern.FindAllStringIndex(filter, -1)
	if len(matches) == 0 {
		return errors.New("derivation pattern matched nothing in the identity filter")
	}
	covered := func(at int) bool {
		for _, span := range matches {
			if at >= span[0] && at < span[1] {
				return true
			}
		}
		return false
	}
	rest, base := filter, 0
	for {
		at := strings.Index(rest, "fact_kind")
		if at < 0 {
			break
		}
		pos := base + at
		ctx := rest[at:]
		if len(ctx) > 60 {
			ctx = ctx[:60]
		}
		if !covered(pos) {
			return fmt.Errorf("fact_kind mention at offset %d is outside the derivation pattern: %q", pos, ctx)
		}
		after := rest[at+len("fact_kind"):]
		trimmed := strings.TrimLeft(after, " \t\n")
		positive := strings.HasPrefix(trimmed, "=") ||
			(strings.HasPrefix(trimmed, "IN") && len(trimmed) > 2 &&
				(trimmed[2] == '(' || trimmed[2] == ' ' || trimmed[2] == '\t' || trimmed[2] == '\n'))
		if !positive {
			return fmt.Errorf("fact_kind mention at offset %d uses an operator the derivation cannot express positively: %q", pos, ctx)
		}
		rest = rest[at+len("fact_kind"):]
		base += at + len("fact_kind")
	}
	return nil
}

const (
	MaxDeltaChainDepth           = deltachain.MaxDepth
	deltaUnionTargetQuery        = deltachain.TargetQuery
	deltaUnionBaseQuery          = deltachain.BaseQuery
	deltaUnionBasePrunedQuery    = deltachain.BasePrunedQuery
	deltaReadReasonBaseMissing   = deltachain.ReasonBaseMissing
	deltaReadReasonScopeMismatch = deltachain.ReasonScopeMismatch
)

type (
	deltaUnionCommits = deltachain.Commits
)

var (
	deltaUnionCommitsFor             = deltachain.CommitsFor
	newFactIDOwnerConflictError      = factstreaming.NewFactIDOwnerConflictError
	recordFactIDOwnerConflict        = factstreaming.RecordFactIDOwnerConflict
	domainFamilyListLiteral          = pgshared.DomainFamilyListLiteral
	upsertFactBatchReturningAccepted = factstreaming.UpsertFactBatchReturningAccepted
	upsertFactBatchClassified        = factstreaming.UpsertFactBatchClassified
	upsertStreamingFacts             = factstreaming.UpsertStreamingFacts

	IsCentralVersionDeclaration = factkeys.IsCentralVersionDeclaration

	guardedFactValuesFor = factstreaming.GuardedFactValuesFor
)

func (s FactStore) countGuardFacts(ctx context.Context, scopeID, generationID string) (pgshared.GuardFactCounts, bool, error) {
	return pgshared.CountGuardFacts(ctx, s.database, s.logger, scopeID, generationID)
}

type evidenceRecord struct {
	generationID   string
	evidenceKind   string
	relType        string
	sourceRepoID   string
	targetRepoID   string
	sourceEntityID string
	targetEntityID string
	confidence     float64
	rationale      string
	details        map[string]any
}

func nullableToString(v any) string {
	if v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return s
}

func parseJSONBytes(v any) map[string]any {
	b, ok := v.([]byte)
	if !ok {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil
	}
	return m
}
