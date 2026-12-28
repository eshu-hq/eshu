// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intent

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// UnusableDeltaScopeReason is the bounded unroutable reason for a refresh
// intent on a delta generation whose delta file scope is unusable.
const UnusableDeltaScopeReason = "unusable_delta_scope"

// UnusableDeltaScopeError is the fail-closed rejection for delta retracts.
type UnusableDeltaScopeError struct {
	SampleRepositoryID string
	DeltaRowCount      int
	RowCarriesNoPaths  bool
}

// NewUnusableDeltaScopeRowError builds the rejection for one row with no paths.
func NewUnusableDeltaScopeRowError(repositoryID string) *UnusableDeltaScopeError {
	return &UnusableDeltaScopeError{SampleRepositoryID: repositoryID, DeltaRowCount: 1, RowCarriesNoPaths: true}
}

// NewUnusableDeltaScopeBatchError builds the rejection for a batch with no paths.
func NewUnusableDeltaScopeBatchError(deltaRowCount int) *UnusableDeltaScopeError {
	return &UnusableDeltaScopeError{DeltaRowCount: deltaRowCount}
}

// Error reports the fail-closed rejection.
func (e *UnusableDeltaScopeError) Error() string {
	if e.RowCarriesNoPaths {
		return fmt.Sprintf(
			"delta retract requires delta_file_paths: repository %q carries none",
			e.SampleRepositoryID,
		)
	}
	return fmt.Sprintf(
		"delta retract requires delta_file_paths: no path survived across %d delta-flagged row(s)",
		e.DeltaRowCount,
	)
}

// IsUnusableDeltaScopeError reports whether err wraps the rejection.
func IsUnusableDeltaScopeError(err error) bool {
	var target *UnusableDeltaScopeError
	return errors.As(err, &target)
}

// RowHasUsableDeltaScope reports whether a row carries a usable delta scope.
func RowHasUsableDeltaScope(row Row) bool {
	if !boolPayload(row.Payload, "delta_projection") {
		return true
	}
	return len(usableDeltaFilePaths(row.Payload)) > 0
}

// RowHasUnusableDeltaScope reports the fail-closed shape.
func RowHasUnusableDeltaScope(row Row) bool {
	if !boolPayload(row.Payload, "delta_projection") {
		return false
	}
	return len(usableDeltaFilePaths(row.Payload)) == 0
}

// SplitUnusableDeltaScopeRows partitions retract rows by scope usability.
func SplitUnusableDeltaScopeRows(rows []Row) (usable, unusable []Row) {
	for _, row := range rows {
		if RowHasUnusableDeltaScope(row) {
			unusable = append(unusable, row)
			continue
		}
		usable = append(usable, row)
	}
	return usable, unusable
}

// UnroutableRowForUnusableDeltaScope builds the dead-letter row.
func UnroutableRowForUnusableDeltaScope(row Row, evidenceSource string, decidedAt time.Time) UnroutableRow {
	return UnroutableRow{
		IntentID:         row.IntentID,
		ProjectionDomain: row.ProjectionDomain,
		PartitionKey:     row.PartitionKey,
		RepositoryID:     RowRepoID(row),
		ScopeID:          row.ScopeID,
		GenerationID:     row.GenerationID,
		EvidenceSource:   evidenceSource,
		Reason:           UnusableDeltaScopeReason,
		DecidedAt:        decidedAt.UTC(),
	}
}

func boolPayload(payload map[string]any, key string) bool {
	switch value := payload[key].(type) {
	case bool:
		return value
	case string:
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			return false
		}
		return strings.EqualFold(trimmed, "true")
	default:
		return false
	}
}

func usableDeltaFilePaths(payload map[string]any) []string {
	if payload == nil {
		return nil
	}
	value, ok := payload["delta_file_paths"]
	if !ok || value == nil {
		return nil
	}
	var raw []string
	switch typed := value.(type) {
	case []string:
		raw = typed
	case []any:
		raw = make([]string, 0, len(typed))
		for _, item := range typed {
			text := strings.TrimSpace(fmt.Sprint(item))
			if text == "" || text == "<nil>" {
				continue
			}
			raw = append(raw, text)
		}
	default:
		return nil
	}
	paths := make([]string, 0, len(raw))
	for _, p := range raw {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			paths = append(paths, trimmed)
		}
	}
	return paths
}
