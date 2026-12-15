// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coverage

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// CoverageState classifies one (account_id, region, source_service) matrix cell.
type CoverageState string

const (
	// CoverageStateCovered indicates a succeeded service attempt with no coverage gap warnings.
	CoverageStateCovered CoverageState = "covered"
	// CoverageStateCapped indicates collection hit a configured finding or pagination cap.
	CoverageStateCapped CoverageState = "capped"
	// CoverageStateNotSubscribed indicates the service is not subscribed/enabled in the scope.
	CoverageStateNotSubscribed CoverageState = "not_subscribed"
	// CoverageStateUnread indicates the service was skipped, permission-denied, budget-exhausted, or degraded without a specific gap warning.
	CoverageStateUnread CoverageState = "unread"
	// CoverageStateFailed indicates a failed service attempt or hard loader failure.
	CoverageStateFailed CoverageState = "failed"
)

// AttemptOutcome is the collapsed aws_service_attempt outcome for one matrix cell.
type AttemptOutcome string

const (
	// AttemptOutcomeSucceeded marks a completed service collection attempt.
	AttemptOutcomeSucceeded AttemptOutcome = "succeeded"
	// AttemptOutcomeDegraded marks a partially completed service collection attempt.
	AttemptOutcomeDegraded AttemptOutcome = "degraded"
	// AttemptOutcomeFailed marks a failed service collection attempt.
	AttemptOutcomeFailed AttemptOutcome = "failed"
	// AttemptOutcomeNotAttempted marks a cell with gap warnings but no recorded service attempt.
	AttemptOutcomeNotAttempted AttemptOutcome = "not_attempted"
)

// MatrixFilter restricts active-generation AWS scan coverage matrix reads.
type MatrixFilter struct {
	Scoped          bool
	AllowedScopeIDs []string
	AccountID       string
	Region          string
	SourceService   string
	Status          string
}

// MatrixRow represents one deterministic (account_id, region, source_service) cell.
type MatrixRow struct {
	AccountID       string         `json:"account_id"`
	AccountName     string         `json:"account_name,omitempty"`
	Region          string         `json:"region"`
	SourceService   string         `json:"source_service"`
	CoverageState   CoverageState  `json:"coverage_state"`
	AttemptOutcome  AttemptOutcome `json:"attempt_outcome"`
	LastAttemptedAt string         `json:"last_attempted_at,omitempty"`
	WarningSummary  string         `json:"warning_summary,omitempty"`
}

// MatrixSummary aggregates matched matrix rows prior to pagination slicing.
type MatrixSummary struct {
	AccountsObserved int            `json:"accounts_observed"`
	RegionsObserved  int            `json:"regions_observed"`
	CountsByState    map[string]int `json:"counts_by_state"`
	CountsByService  map[string]int `json:"counts_by_service"`
}

// MatrixResult carries the sorted, filtered coverage matrix rows, rollup
// summary across all matched rows, whether active-generation AWS coverage
// evidence was observed prior to source_service/status filtering, and
// bounded-read truncation flags.
type MatrixResult struct {
	Rows              []MatrixRow
	Summary           MatrixSummary
	ObservedData      bool
	ScopesTruncated   bool
	AttemptsTruncated bool
	WarningsTruncated bool
}

// CanonicalCoverageState validates and normalizes a coverage_state filter token.
func CanonicalCoverageState(raw string) (CoverageState, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(CoverageStateCovered):
		return CoverageStateCovered, true
	case string(CoverageStateCapped):
		return CoverageStateCapped, true
	case string(CoverageStateNotSubscribed):
		return CoverageStateNotSubscribed, true
	case string(CoverageStateUnread):
		return CoverageStateUnread, true
	case string(CoverageStateFailed):
		return CoverageStateFailed, true
	default:
		return "", false
	}
}

// EmptyMatrixSummary returns an initialized zero-count summary with all closed
// coverage states present and an empty counts_by_service map.
func EmptyMatrixSummary() MatrixSummary {
	return MatrixSummary{
		CountsByState: map[string]int{
			string(CoverageStateCovered):       0,
			string(CoverageStateCapped):        0,
			string(CoverageStateNotSubscribed): 0,
			string(CoverageStateUnread):        0,
			string(CoverageStateFailed):        0,
		},
		CountsByService: map[string]int{},
	}
}

// ReadMatrix reads active-generation aws_service_attempt and aws_warning facts
// across authorized active AWS scopes and builds a deterministic per-(account_id,
// region, source_service) coverage matrix with top-level rollup summary.
func (s *Store) ReadMatrix(ctx context.Context, filter MatrixFilter) (MatrixResult, error) {
	if s == nil || s.reader == nil {
		return MatrixResult{}, fmt.Errorf("security findings coverage reader is required")
	}
	if filter.Scoped && len(filter.AllowedScopeIDs) == 0 {
		return MatrixResult{Rows: []MatrixRow{}, Summary: EmptyMatrixSummary()}, nil
	}

	wantService := ""
	if rawSvc := strings.TrimSpace(filter.SourceService); rawSvc != "" {
		canonical, ok := CanonicalMatrixService(rawSvc)
		if !ok {
			return MatrixResult{Rows: []MatrixRow{}, Summary: EmptyMatrixSummary()}, nil
		}
		wantService = canonical
	}

	wantState := CoverageState("")
	if rawStatus := strings.TrimSpace(filter.Status); rawStatus != "" {
		canonical, ok := CanonicalCoverageState(rawStatus)
		if !ok {
			return MatrixResult{Rows: []MatrixRow{}, Summary: EmptyMatrixSummary()}, nil
		}
		wantState = canonical
	}

	accountID := strings.TrimSpace(filter.AccountID)
	region := strings.TrimSpace(filter.Region)

	rows, err := s.queryMatrixRows(ctx, filter, accountID, region)
	if err != nil {
		return MatrixResult{}, fmt.Errorf("read security findings coverage matrix: %w", err)
	}
	defer func() { _ = rows.Close() }()

	cells := map[matrixCellKey]*matrixCellAcc{}
	attemptsPerScope := map[string]int{}
	warningsPerScope := map[string]int{}
	var (
		observedData      bool
		scopesTruncated   bool
		attemptsTruncated bool
		warningsTruncated bool
	)

	for rows.Next() {
		rec, err := scanMatrixRow(rows)
		if err != nil {
			return MatrixResult{}, fmt.Errorf("scan security findings coverage matrix row: %w", err)
		}
		if rec.scopeTruncRow {
			scopesTruncated = true
			continue
		}

		switch rec.rowKind {
		case "attempt":
			attemptsPerScope[rec.scopeID]++
			if attemptsPerScope[rec.scopeID] > MaxAttemptsPerScope {
				attemptsTruncated = true
				continue
			}
		case "warning":
			warningsPerScope[rec.scopeID]++
			if warningsPerScope[rec.scopeID] > MaxWarningsPerScope {
				warningsTruncated = true
				continue
			}
		default:
			continue
		}

		service, effAccount, effRegion, ok := matchMatrixRowScope(
			rec.serviceKind, rec.scopeID, rec.rowAccount, rec.rowRegion, accountID, region,
		)
		if !ok {
			continue
		}

		key := matrixCellKey{accountID: effAccount, region: effRegion, service: service}
		switch rec.rowKind {
		case "attempt":
			outcome, valid := normalizeAttemptOutcome(rec.rawOutcome)
			if !valid {
				continue
			}
			observedData = true
			if wantService != "" && service != wantService {
				continue
			}
			cell := getOrCreateCell(cells, key)
			cell.recordAccountName(rec.rowAcctName)
			cell.recordAttempt(outcome, rec.observedAt)
		case "warning":
			class := ClassifyMatrixWarningGap(service, rec.warningKind, rec.effect, rec.errorCode, rec.operation, rec.stream)
			if class == MatrixWarningNone {
				continue
			}
			observedData = true
			if wantService != "" && service != wantService {
				continue
			}
			cell := getOrCreateCell(cells, key)
			cell.recordAccountName(rec.rowAcctName)
			cell.recordWarning(class, formatWarningNote(rec.warningKind, rec.effect, rec.errorCode, rec.message))
		}
	}
	if err := rows.Err(); err != nil {
		return MatrixResult{}, fmt.Errorf("iterate security findings coverage matrix rows: %w", err)
	}

	matched := buildSortedMatrixRows(cells, wantState)
	summary := summarizeMatrixRows(matched)
	return MatrixResult{
		Rows:              matched,
		Summary:           summary,
		ObservedData:      observedData,
		ScopesTruncated:   scopesTruncated,
		AttemptsTruncated: attemptsTruncated,
		WarningsTruncated: warningsTruncated,
	}, nil
}

type scannedMatrixRow struct {
	rowKind       string
	scopeID       string
	rowAccount    string
	rowAcctName   string
	rowRegion     string
	serviceKind   string
	rawOutcome    string
	observedAt    sql.NullTime
	warningKind   string
	effect        string
	errorCode     string
	operation     string
	stream        string
	message       string
	scopeTruncRow bool
}

func scanMatrixRow(rows db.Rows) (scannedMatrixRow, error) {
	var rec scannedMatrixRow
	err := rows.Scan(
		&rec.rowKind,
		&rec.scopeID,
		&rec.rowAccount,
		&rec.rowAcctName,
		&rec.rowRegion,
		&rec.serviceKind,
		&rec.rawOutcome,
		&rec.observedAt,
		&rec.warningKind,
		&rec.effect,
		&rec.errorCode,
		&rec.operation,
		&rec.stream,
		&rec.message,
		&rec.scopeTruncRow,
	)
	return rec, err
}

func (s *Store) queryMatrixRows(
	ctx context.Context,
	filter MatrixFilter,
	accountID, region string,
) (db.Rows, error) {
	switch {
	case filter.Scoped:
		return s.reader.QueryContext(
			ctx,
			ActiveMatrixScopedSQL,
			array.StringArray(filter.AllowedScopeIDs),
			accountID,
			region,
			MaxScopes+1,
			MaxScopes,
			MaxAttemptsPerScope+1,
			MaxWarningsPerScope+1,
		)
	case accountID != "":
		return s.reader.QueryContext(
			ctx,
			ActiveMatrixByAccountSQL,
			accountID,
			region,
			MaxScopes+1,
			MaxScopes,
			MaxAttemptsPerScope+1,
			MaxWarningsPerScope+1,
		)
	default:
		return s.reader.QueryContext(
			ctx,
			ActiveMatrixAllSQL,
			region,
			MaxScopes+1,
			MaxScopes,
			MaxAttemptsPerScope+1,
			MaxWarningsPerScope+1,
		)
	}
}

func matchMatrixRowScope(
	serviceKind, scopeID, rowAccount, rowRegion, filterAccount, filterRegion string,
) (service, effAccount, effRegion string, ok bool) {
	service, ok = CanonicalMatrixService(serviceKind)
	if !ok {
		return "", "", "", false
	}
	scopeAcct, scopeRegion, rawSlice, _ := cloudjoin.ParseAWSScopeID(scopeID)
	if !secfinding.WarningCoversSlice(service, rawSlice) {
		return "", "", "", false
	}
	if !secfinding.WarningAccountMatches(rowAccount, scopeAcct) {
		return "", "", "", false
	}
	effAccount = strings.TrimSpace(rowAccount)
	if effAccount == "" {
		effAccount = scopeAcct
	}
	if effAccount == "" {
		return "", "", "", false
	}
	if filterAccount != "" && effAccount != filterAccount {
		return "", "", "", false
	}
	effRegion = strings.TrimSpace(rowRegion)
	if effRegion == "" {
		effRegion = scopeRegion
	}
	if effRegion == "" {
		return "", "", "", false
	}
	if filterRegion != "" && effRegion != filterRegion {
		return "", "", "", false
	}
	return service, effAccount, effRegion, true
}
