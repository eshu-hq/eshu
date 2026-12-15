// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coverage

import (
	"database/sql"
	"sort"
	"strings"
	"time"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
)

type matrixCellKey struct {
	accountID string
	region    string
	service   string
}

type matrixWarningNote struct {
	rank int
	text string
}

type matrixCellAcc struct {
	accountName    string
	hasAttempt     bool
	attemptOutcome AttemptOutcome
	lastAttempted  time.Time
	hasLastAttempt bool
	hasNotSub      bool
	hasFailed      bool
	hasUnread      bool
	hasCapped      bool
	warningNotes   map[string]int
}

func (c *matrixCellAcc) recordAccountName(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	if c.accountName == "" || name < c.accountName {
		c.accountName = name
	}
}

func (c *matrixCellAcc) recordAttempt(outcome AttemptOutcome, observedAt sql.NullTime) {
	if !c.hasAttempt {
		c.hasAttempt = true
		c.attemptOutcome = outcome
	} else if attemptSeverityRank(outcome) > attemptSeverityRank(c.attemptOutcome) {
		c.attemptOutcome = outcome
	}
	if observedAt.Valid {
		ts := observedAt.Time.UTC()
		if !c.hasLastAttempt || ts.After(c.lastAttempted) {
			c.lastAttempted = ts
			c.hasLastAttempt = true
		}
	}
}

func (c *matrixCellAcc) recordWarning(class MatrixWarningClass, summary string) {
	switch class {
	case MatrixWarningNotSubscribed:
		c.hasNotSub = true
	case MatrixWarningFailed:
		c.hasFailed = true
	case MatrixWarningUnread:
		c.hasUnread = true
	case MatrixWarningCapped:
		c.hasCapped = true
	case MatrixWarningNone:
		return
	}
	if summary == "" {
		return
	}
	if c.warningNotes == nil {
		c.warningNotes = map[string]int{}
	}
	rank := warningClassRank(class)
	if prev, seen := c.warningNotes[summary]; !seen || rank < prev {
		c.warningNotes[summary] = rank
	}
}

func getOrCreateCell(cells map[matrixCellKey]*matrixCellAcc, key matrixCellKey) *matrixCellAcc {
	cell := cells[key]
	if cell == nil {
		cell = &matrixCellAcc{}
		cells[key] = cell
	}
	return cell
}

func normalizeAttemptOutcome(raw string) (AttemptOutcome, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case awsv1.AttemptOutcomeSucceeded:
		return AttemptOutcomeSucceeded, true
	case awsv1.AttemptOutcomeDegraded:
		return AttemptOutcomeDegraded, true
	case awsv1.AttemptOutcomeFailed:
		return AttemptOutcomeFailed, true
	default:
		return "", false
	}
}

func attemptSeverityRank(outcome AttemptOutcome) int {
	switch outcome {
	case AttemptOutcomeFailed:
		return 3
	case AttemptOutcomeDegraded:
		return 2
	case AttemptOutcomeSucceeded:
		return 1
	default:
		return 0
	}
}

func warningClassRank(class MatrixWarningClass) int {
	switch class {
	case MatrixWarningNotSubscribed:
		return 1
	case MatrixWarningFailed:
		return 2
	case MatrixWarningUnread:
		return 3
	case MatrixWarningCapped:
		return 4
	default:
		return 5
	}
}

// resolveCellCoverageState applies deterministic precedence across attempt and
// warning signals for one (account_id, region, source_service) cell:
//
//  1. not_subscribed (highest precedence: service disabled/unsubscribed)
//  2. failed (explicit failed attempt or non-budget loader_failed warning)
//  3. unread (permission denied, claim budget exhausted, or service skipped)
//  4. capped (finding or pagination cap truncation; takes precedence over degraded attempt)
//  5. unread (fallback when attempt outcome is degraded with no specific gap warning)
//  6. covered (succeeded attempt with zero gap warnings)
func resolveCellCoverageState(c *matrixCellAcc) (CoverageState, AttemptOutcome) {
	outcome := AttemptOutcomeNotAttempted
	if c.hasAttempt {
		outcome = c.attemptOutcome
	}
	switch {
	case c.hasNotSub:
		return CoverageStateNotSubscribed, outcome
	case outcome == AttemptOutcomeFailed || c.hasFailed:
		return CoverageStateFailed, outcome
	case c.hasUnread:
		return CoverageStateUnread, outcome
	case c.hasCapped:
		return CoverageStateCapped, outcome
	case outcome == AttemptOutcomeDegraded:
		return CoverageStateUnread, outcome
	case outcome == AttemptOutcomeSucceeded:
		return CoverageStateCovered, outcome
	default:
		return CoverageStateUnread, outcome
	}
}

func buildSortedMatrixRows(cells map[matrixCellKey]*matrixCellAcc, wantState CoverageState) []MatrixRow {
	rows := make([]MatrixRow, 0, len(cells))
	for key, acc := range cells {
		state, outcome := resolveCellCoverageState(acc)
		if wantState != "" && state != wantState {
			continue
		}
		lastAttempted := ""
		if acc.hasLastAttempt {
			lastAttempted = acc.lastAttempted.UTC().Format(time.RFC3339)
		}
		rows = append(rows, MatrixRow{
			AccountID:       key.accountID,
			AccountName:     acc.accountName,
			Region:          key.region,
			SourceService:   key.service,
			CoverageState:   state,
			AttemptOutcome:  outcome,
			LastAttemptedAt: lastAttempted,
			WarningSummary:  formatCellWarningSummary(acc.warningNotes),
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].AccountID != rows[j].AccountID {
			return rows[i].AccountID < rows[j].AccountID
		}
		if rows[i].Region != rows[j].Region {
			return rows[i].Region < rows[j].Region
		}
		return rows[i].SourceService < rows[j].SourceService
	})
	return rows
}

func summarizeMatrixRows(rows []MatrixRow) MatrixSummary {
	summary := EmptyMatrixSummary()
	accounts := make(map[string]struct{}, len(rows))
	regions := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		if row.AccountID != "" {
			accounts[row.AccountID] = struct{}{}
		}
		if row.Region != "" {
			regions[row.Region] = struct{}{}
		}
		summary.CountsByState[string(row.CoverageState)]++
		summary.CountsByService[row.SourceService]++
	}
	summary.AccountsObserved = len(accounts)
	summary.RegionsObserved = len(regions)
	return summary
}

func formatWarningNote(warningKind, effect, errorCode, message string) string {
	wk := strings.TrimSpace(warningKind)
	eff := strings.TrimSpace(effect)
	ec := strings.TrimSpace(errorCode)
	msg := strings.TrimSpace(message)

	var note string
	switch {
	case eff != "" && ec != "":
		note = eff + " (" + ec + ")"
	case eff != "":
		note = eff
	case wk != "" && ec != "":
		note = wk + " (" + ec + ")"
	case wk != "" && msg != "":
		note = wk + ": " + msg
	case wk != "":
		note = wk
	default:
		note = msg
	}
	return truncateWarningText(note, maxWarningSummaryBytes)
}

func formatCellWarningSummary(notes map[string]int) string {
	if len(notes) == 0 {
		return ""
	}
	ordered := make([]matrixWarningNote, 0, len(notes))
	for text, rank := range notes {
		ordered = append(ordered, matrixWarningNote{rank: rank, text: text})
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].rank != ordered[j].rank {
			return ordered[i].rank < ordered[j].rank
		}
		return ordered[i].text < ordered[j].text
	})
	parts := make([]string, 0, len(ordered))
	for _, n := range ordered {
		parts = append(parts, n.text)
	}
	return truncateWarningText(strings.Join(parts, "; "), maxWarningSummaryBytes)
}

func truncateWarningText(raw string, maxBytes int) string {
	if maxBytes <= 0 || len(raw) <= maxBytes {
		return raw
	}
	if maxBytes <= 3 {
		return raw[:maxBytes]
	}
	return raw[:maxBytes-3] + "..."
}
